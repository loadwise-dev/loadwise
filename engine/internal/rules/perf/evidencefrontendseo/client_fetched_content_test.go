package evidencefrontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func contentExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/content.ts", Path: "/content.ts"}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0].Expression()
}

func TestStateSetterBindings(t *testing.T) {
	for _, pattern := range []string{"[items, setItems]", "[, setItems]", "[items, ]", "[{items}, setItems]"} {
		statement := contentExpression("() => {const " + pattern + " = useState()}").Body().Statements()[0]
		binding := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Name()
		state, setter, ok := stateSetterNames(binding)
		want := pattern == "[items, setItems]"
		if ok != want || ok && (state != "items" || setter != "setItems") {
			t.Errorf("stateSetterNames(%s) = %q, %q, %t", pattern, state, setter, ok)
		}
	}
}

func TestReturnedValuePrefersLastDirectReturn(t *testing.T) {
	for _, source := range []string{"res => res", "res => {return other; return res; if (ok) return cached}"} {
		value := returnedValue(contentExpression(source))
		if value == nil || !ast.IsIdentifier(value) || value.Text() != "res" {
			t.Errorf("wrong return expression in %s", source)
		}
	}
	if returnedValue(contentExpression("res => {return res; return}")) != nil {
		t.Error("last bare return must end the chain")
	}
}

func TestGetRequestRespectsLastAssignmentAndUnknownOptions(t *testing.T) {
	for _, example := range []struct {
		args string
		want bool
	}{
		{"", true}, {"url", true}, {"url, opts", false},
		{"url, {method: 'post', method: 'GeT'}", true},
		{"url, {method: 'GET', method: 'POST'}", false},
		{"url, {method}", false}, {"url, {method: 'GET', ...other}", false},
		{"url, {[key]: 0}", false}, {"url, {['method']: `GET`}", true},
		{"url, {body: 'value', body: null}", true}, {"url, {body: null, body: 1}", false},
		{"new Request(url, {method: 'POST'})", false},
		{"new Other(url, {method: 'POST'})", false},
		{"new Request(url, {method: 'POST'}), {}", false},
		{"new Request(url, {method: 'POST'}), {cache: 'no-store'}", false},
		{"new Request(new Request(url, {method: 'PATCH'}), {cache: 'reload'}), {}", false},
		{"new Request(url, {method: 'POST'}), {method:'gEt'}", true},
		{"new Request(url, {method: 'GET'}), {method:'POST'}", false},
		{"new Request(url, {method: 'GET'}), {cache:'reload'}", true},
	} {
		call := contentExpression("fetch(" + example.args + ")")
		if got := IsGetRequest(tsx.Arguments(call), nil); got != example.want {
			t.Errorf("IsGetRequest(%s) = %t, want %t", example.args, got, example.want)
		}
	}
}

func TestComponentWriteAndLiteralValues(t *testing.T) {
	for _, example := range []struct {
		source               string
		appendValue, literal bool
	}{
		{"items = -1", false, true}, {"items = +response.total", false, false},
		{"(items).push(...response)", true, false}, {"items.push(null)", true, true},
		{"items = undefined", false, true}, {"items = `x`", false, true},
	} {
		write := ComponentWrite(contentExpression(example.source))
		if write == nil || write.Target.Text() != "items" || write.Append != example.appendValue || IsLiteralValue(write.Value) != example.literal {
			t.Errorf("unexpected component write in %s", example.source)
		}
	}
	for _, source := range []string{"items += 2", "items.unshift(item)", "items.push(a, b)"} {
		if ComponentWrite(contentExpression(source)) != nil {
			t.Errorf("unexpected match for %s", source)
		}
	}
}

func TestResponseValueExcludesTestsAndDeferredFunctions(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"response ? 1 : 2", false}, {"true ? response : 2", true},
		{"response && 1", false}, {"response || 1", true}, {"response ?? 1", true},
		{"(response, 1)", false}, {"() => response", false}, {"[response]", true},
	} {
		value := contentExpression(example.source)
		matches := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "response" }
		var source *ast.Node
		tsx.ForEachDescendant(value, func(node *ast.Node) {
			if matches(node) {
				source = node
			}
		})
		if got := readsResponse(value, nil, source, matches, nil); got != example.want {
			t.Errorf("readsResponse(%q) = %t, want %t", example.source, got, example.want)
		}
	}
}

func TestPromiseHandoffStopsWhenCallbackDropsResponse(t *testing.T) {
	const filename = "/chains.ts"
	const source = `
		fetch(url).then(res => res.json()).catch(log).then(setItems)
		fetch(url).then(res => { const body = res.json(); return body.items }).then(setItems)
		fetch(url).then(res => res.json().then(() => cached)).then(setItems)
		fetch(url).then(res => other).then(setItems)
		fetch(url).then(({items}) => items).then(setItems)
		fetch(url).then(res => res.json().then(data => data.items)).then(setItems)
	`
	fileSystem := vfstest.FromMap(map[string]string{filename: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	statements := tsx.Statements(program.GetSourceFile(filename).AsNode())
	for i, want := range []bool{true, true, false, false, false, true} {
		last := statements[i].Expression()
		fetch := last
		for ast.IsPropertyAccessExpression(fetch.Expression()) {
			fetch = fetch.Expression().Expression()
		}
		chain := chainedResponseParameters(fetch, typeChecker)
		if (chain.handoff == last) != want {
			t.Errorf("chain %d has setter handoff %t, want %t", i, chain.handoff == last, want)
		}
	}
}
