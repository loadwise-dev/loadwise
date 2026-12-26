package coreresource2

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func parse(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"}, source, core.ScriptKindTS)
}

func firstOfKind(file *ast.SourceFile, kind ast.Kind) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found == nil && node.Kind == kind {
			found = node
		}
		node.ForEachChild(func(child *ast.Node) bool {
			visit(child)
			return false
		})
	}
	visit(file.AsNode())
	return found
}

func TestNameWordsSplitCamelCaseAndSeparators(test *testing.T) {
	cases := map[string][]string{
		"userValidator":   {"user", "validator"},
		"validate_body":   {"validate", "body"},
		"HTTPValidation":  {"http", "validation"},
		"invalidateCache": {"invalidate", "cache"},
		"":                {""},
	}
	for name, expected := range cases {
		if actual := nameWords(name); !slices.Equal(actual, expected) {
			test.Errorf("nameWords(%q) = %q, want %q", name, actual, expected)
		}
	}
	if !isValidatorName("userValidator") || isValidatorName("invalidateCache") {
		test.Error("a whole word of the name must be a validator word")
	}
}

func TestSliceBeforeReadsAMissingHandlerFromTheEnd(test *testing.T) {
	file := parse("f(a, b, c);")
	arguments := astkit.Arguments(firstOfKind(file, ast.KindCallExpression))
	if got := sliceBefore(arguments, arguments[1]); len(got) != 1 || got[0] != arguments[0] {
		test.Errorf("sliceBefore(handler at 1) = %v", got)
	}
	if got := sliceBefore(arguments, firstOfKind(file, ast.KindCallExpression)); len(got) != 2 {
		test.Errorf("slice(0, -1) of three items has %d items", len(got))
	}
}

func TestIsBehindValidatorMiddleware(test *testing.T) {
	cases := map[string]bool{
		"router.post('/', userValidator, (req) => { use(req.body); });":                           true,
		"router.post('/', [body('id').isInt(), (req) => { use(req); }]);":                         true,
		"router.post('/', (req) => { use(req); });":                                               false,
		"router.post('/', cache(query), (req) => { use(req); });":                                 false,
		"const handler = (req) => { use(req); }; router.get('/', validate, handler);":             true,
		"const handler = (req) => { use(req); }; router.get('/', validate, handler); handler(1);": false,
	}
	for source, expected := range cases {
		file := parse(source)
		var use *ast.Node
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if node.Kind == ast.KindIdentifier && node.Text() == "use" {
				use = node
			}
			node.ForEachChild(func(child *ast.Node) bool {
				visit(child)
				return false
			})
		}
		visit(file.AsNode())
		if actual := IsBehindValidatorMiddleware(use); actual != expected {
			test.Errorf("%s: got %v, want %v", source, actual, expected)
		}
	}
}

func TestBindsNameAndConstObjectNamed(test *testing.T) {
	pattern := firstOfKind(parse("const [a, , { b, c: [d] }, ...e] = value;"), ast.KindArrayBindingPattern)
	for _, name := range []string{"a", "b", "d", "e"} {
		if !BindsName(pattern, name) {
			test.Errorf("pattern must bind %s", name)
		}
	}
	if BindsName(pattern, "c") || BindsName(pattern, "value") {
		test.Error("a property name and the initializer are not bindings")
	}
	file := parse("const schema = ({ a: 1 }) as const; function f(schema) { return schema; } function g() { return schema; }")
	references := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier && node.Text() == "schema" && node.Parent.Kind == ast.KindReturnStatement {
			references = append(references, node)
		}
		node.ForEachChild(func(child *ast.Node) bool {
			visit(child)
			return false
		})
	}
	visit(file.AsNode())
	if len(references) != 2 {
		test.Fatalf("references = %d", len(references))
	}
	if ConstObjectNamed(references[0]) != nil {
		test.Error("a shadowing parameter must not borrow the outer schema")
	}
	if object := ConstObjectNamed(references[1]); object == nil || object.Kind != ast.KindObjectLiteralExpression {
		test.Errorf("the outer const object is the schema: %v", object)
	}
	if BindingOf(references[0], nil).Kind != ast.KindParameter || BindingOf(references[1], nil).Kind != ast.KindVariableDeclaration {
		test.Error("BindingOf must resolve each name to the innermost declaration")
	}
}

func TestSwallowedErrorHelpers(test *testing.T) {
	file := parse("try { run(); } catch (error) { await this.logger.warn(`failed, will continue`, 'x'); }\nreturn Response.json({ ok: false }, { status: 503 });")
	call := firstOfKind(file, ast.KindCallExpression)
	log := CallOf(firstOfKind(file, ast.KindCatchClause).AsCatchClause().Block.Statements()[0])
	if log == nil || !slices.Equal(CalleeNames(log), []string{"this", "logger", "warn"}) {
		test.Fatalf("callee names = %v", CalleeNames(log))
	}
	if !IsLoggingCall(log) || IsLoggingCall(call) || IsCleanupCall(firstOfKind(file, ast.KindExpressionStatement)) {
		test.Error("only the logger call logs")
	}
	if MessageText(log) != "failed, will continue x" || !LogExplainsFallback([]*ast.Node{log.Parent.Parent}) {
		test.Errorf("message text = %q", MessageText(log))
	}
	if !InsideCleanupPath(log) || InsideCleanupPath(call) {
		test.Error("the catch clause is a cleanup path, the try block is not")
	}
	returned := firstOfKind(file, ast.KindReturnStatement)
	if !ReportsFailure(returned) {
		test.Error("Response.json with a 5xx status reports the failure")
	}
	if ReportsFailure(firstOfKind(parse("return Response.json({}, { status: 200 });"), ast.KindReturnStatement)) {
		test.Error("a 200 status is not a failure")
	}
}

func TestCommentHelpers(test *testing.T) {
	source := "try { a(); } catch (e) { // ignore, this is expected\n}\n// unrelated words\nb();\n/* the failure is harmless */\nc();"
	file := parse(source)
	block := firstOfKind(file, ast.KindCatchClause).AsCatchClause().Block
	if !HasComment(file, block) {
		test.Error("the catch block holds a comment")
	}
	statements := file.Statements.Nodes
	if HasExplanatoryLeadingComment(file, statements[1].Pos()) {
		test.Error("'unrelated words' does not explain a swallowed error")
	}
	if !HasExplanatoryLeadingComment(file, statements[2].Pos()) {
		test.Error("'failure is harmless' explains a swallowed error")
	}
	if !FallbackWording.Test("skipping the refresh") || FallbackWording.Test("refresh done") {
		test.Error("fallback wording")
	}
}

func TestLoggedFailureContextWithoutAChecker(test *testing.T) {
	cases := map[string]string{
		"try { JSON.parse(input); } catch (error) { console.warn('bad'); }":                                        "The try block parses input, so the logged failure may just mean no valid value was supplied.",
		"try { const out = formatReport(a); console.log(out); } catch (error) { console.warn('display failed'); }": "The failed operation formats diagnostic output. Check whether it affects the underlying operation.",
		"try { work(); } catch (error) { console.warn('nothing to say'); }":                                        "",
	}
	for source, expected := range cases {
		clause := firstOfKind(parse(source), ast.KindCatchClause)
		actual, ok := LoggedFailureContext(clause, nil)
		if actual != expected || ok != (expected != "") {
			test.Errorf("%s: got %q %v", source, actual, ok)
		}
	}
}

func TestOnlyTouchesBrowserStorage(test *testing.T) {
	cases := []struct {
		source  string
		touches bool
		reason  string
	}{
		{"try { window.localStorage.setItem('k', 'v'); } catch {}", true, ""},
		{"try { localStorage.setItem('k', JSON.stringify(value)); } catch {}", true, storageConversionReason},
		{"try { localStorage.setItem('k', 'v'); counter += 1; } catch {}", true, storageStateReason},
		{"try { localStorage.setItem('k', 'v'); save(); } catch {}", false, ""},
		{"try { await localStorage.getItem('k'); } catch {}", false, ""},
		{"const localStorage = fake; try { localStorage.setItem('k', 'v'); } catch {}", true, storageShadowReason},
	}
	for _, testCase := range cases {
		file := parse(testCase.source)
		tryBlock := firstOfKind(file, ast.KindTryStatement).AsTryStatement().TryBlock
		exemption := OnlyTouchesBrowserStorage(tryBlock, nil)
		if (exemption != nil) != testCase.touches || (exemption != nil && exemption.ContextualReason != testCase.reason) {
			test.Errorf("%s: got %+v", testCase.source, exemption)
		}
	}
}

func TestSourceHashMatchesNode(test *testing.T) {
	// createHash('sha256') over `${text.length}:${text}` of each text, with a leading byte order mark dropped.
	const expected = "b4ab9e38e76a7258deea6018f26247e87ea34e19475ebc78e3a3683422af86d9"
	if actual := sourceHash([]string{"\uFEFFabc", "é😀x"}); actual != expected {
		test.Errorf("sourceHash = %s, want %s", actual, expected)
	}
}

func TestProjectInventoryAndSnapshotMatching(test *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/project/a.ts":              "export {};",
		"/project/b/package.json":    "{}",
		"/project/node_modules/x.ts": "ignored",
		"/project/readme.md":         "not a project file but listed",
	}, true)
	inventory, ok := projectInventory(fileSystem, "/project", true)
	if !ok {
		test.Fatal("the inventory must succeed")
	}
	// readme.md and node_modules are not part of the membership.
	entries := []string{"a.ts", hostPath("b/package.json") + ":44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"}
	jsonEntries := `["` + entries[0] + `","` + escapeBackslashes(entries[1]) + `"]`
	if inventory.hash != sha256Of(jsonEntries) {
		test.Errorf("inventory hash %s differs from the hash of %s", inventory.hash, jsonEntries)
	}
	if inventory.directories.Len() != 2 {
		test.Errorf("directories = %v", inventory.directories.Keys())
	}
}

func escapeBackslashes(text string) string {
	return strings.ReplaceAll(text, `\`, `\\`)
}

func sha256Of(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:])
}
