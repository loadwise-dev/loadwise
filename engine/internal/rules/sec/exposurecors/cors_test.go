package exposurecors

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func exposureContext(test *testing.T, source string) *model.SecurityRuleContext {
	test.Helper()
	const path = "/repo/a.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(test.Context())
	test.Cleanup(release)
	file := program.GetSourceFile(path)
	return &model.SecurityRuleContext{Context: &rule.Context{File: file, Text: source, Checker: typeChecker}}
}

func TestRegexBranchesAndFlaws(test *testing.T) {
	branches := topLevelBranches(`🌷(a|b)|[a|b]|c\|d|`)
	if !slices.Equal(branches, []string{"🌷(a|b)", "[a|b]", `c\|d`, ""}) {
		test.Fatalf("branches = %q", branches)
	}
	for _, example := range []struct {
		literal string
		flawed  bool
	}{
		{`/^example.com/i`, true},
		{`/^example\.com$/`, false},
		{`/example.com/`, true},
		{`/^example\.com(:\d+)?/`, true},
		{`/^example.com.*$/`, true},
		{`/^example.com|other.com$/`, true},
		{`/^(www\.)?example\.com$/`, false},
		{`/https:\/\/example.com/i`, true},
		{`/abc/`, false},
	} {
		source, _ := regexParts(example.literal)
		if flawed := patternFlaws(source) != nil; flawed != example.flawed {
			test.Errorf("patternFlaws(%q) present = %v", source, flawed)
		}
	}
}

func TestCorsOptionsOrderAndReasons(test *testing.T) {
	context := exposureContext(test, `
 const origins = [/example.com/, /^ok\.org$/, /two.io/];
 app.enableCors({origin: origins});
 app.enableCors({origin: /other.net/, ...settings});
 app.enableCors({origin: (origin, done) => done(null, origin), credentials: true});
 app.enableCors({origin: (origin) => { true; }, credentials: true});
 app.enableCors({origin: /^.+$/i, credentials: true});
 `)
	var got []string
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, id, message, reason := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason
		if id == RuleId && message != Message || id == corsOriginRegexRuleId && message != corsOriginRegexMessage {
			test.Error("unexpected message", message)
		}
		got = append(got, id+" "+nodeText(node)+" "+reason)
	}
	for _, statement := range context.File.Statements.Nodes[1:] {
		checkCall(statement.Expression(), context)
	}
	want := []string{
		corsOriginRegexRuleId + " /example.com/ " + withoutCredentialsReason,
		corsOriginRegexRuleId + " /two.io/ " + withoutCredentialsReason,
		corsOriginRegexRuleId + " /other.net/ ",
		RuleId + " origin: (origin, done) => done(null, origin) ",
		RuleId + " origin: /^.+$/i ",
	}
	if !slices.Equal(got, want) {
		test.Errorf("findings = %q, want %q", got, want)
	}
}

func TestCredentialsStayInReachableFunctionBody(test *testing.T) {
	const header = "res.setHeader('Access-Control-Allow-Credentials', 'true');"
	for body, want := range map[string]bool{
		header:                            true,
		"if (enabled) { " + header + " }": true,
		"const allow = () => { " + header + " }; allow();": true,
		"load(() => { " + header + " });":                  true,
		"app.use((req, res) => { " + header + " });":       false,
		"if (false) { " + header + " }":                    false,
		"if (true) {} else { " + header + " }":             false,
		"return; " + header:                                false,
		"throw problem; " + header:                         false,
	} {
		file := parseFrontendSource("function handler() { " + body + " }")
		if got := allowsCredentials(tsx.Statements(file.AsNode())[0]); got != want {
			test.Errorf("allowsCredentials(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestCorsMembershipAndDevelopmentGuards(test *testing.T) {
	context := exposureContext(test, `
 function send(origin, allowed) {
  if (allowed.some(x => origin === x)) write();
  if (allowed.some(async x => x === origin)) write();
  if (allowed.some(x => x.test(origin))) write();
  if (allowed.some((x, origin) => x === origin)) write();
  if ("text".includes(origin)) write();
  if (allowed.indexOf(origin) >= 0) write();
  if (allowed.indexOf(origin) >= (0)) write();
  if (!allowed.has(origin)) return;
  write();
 }
 function application() {
 const dev = process.env.NODE_ENV === 'development';
 if (dev && extra) devWrite();
 if (dev || extra) devWrite();
 if (process.env.NODE_ENV !== 'development') return;
 devWrite();
 }
 `)
	var membership, development []bool
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		switch nodeText(node.Expression()) {
		case "write":
			membership = append(membership, IsAllowlistedOrigin(node, "origin", context.Checker))
		case "devWrite":
			development = append(development, UnderDevelopmentGuard(node, context))
		}
	})
	if !slices.Equal(membership, []bool{true, false, true, false, false, true, false, true}) {
		test.Errorf("membership = %v", membership)
	}
	if !slices.Equal(development, []bool{true, false, true}) {
		test.Errorf("development = %v", development)
	}
}

func TestLocalPayloadWriteOrder(test *testing.T) {
	for _, example := range []struct {
		body       string
		suppressed bool
	}{
		{"const alias = payload; payload.stack = 'hidden'; return (payload);", true},
		{"payload['stack'] = null; throw createError({data: payload, status: 500});", true},
		{"payload.stack = 0; inspect(payload); return payload;", false},
		{"payload.stack = 0; payload.stack = later; return payload;", false},
		{"payload.stack = 0; throw createError({data: payload, status: status()});", false},
	} {
		context := exposureContext(test, "function send() { const payload = {stack: original, message: keep}; "+example.body+" }")
		var body, reference *ast.Node
		tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
			if body == nil && ast.IsObjectLiteralExpression(node) {
				body = node
			}
			if ast.IsIdentifier(node) && node.Text() == "payload" {
				reference = node
			}
		})
		var emitted []string
		context.Reporter = func(_ *rule.Context, reported rule.Report) {
			node := reported.Node
			emitted = append(emitted, node.Text())
		}
		wrapped := LocalResponseContext(body, reference, context)
		stack := body.Properties()[0].Initializer()
		if IsSuppressedPayloadNode(stack, context) || IsSuppressedPayloadNode(stack, wrapped) != example.suppressed {
			test.Errorf("incorrect suppression for %s", example.body)
		}
		for _, property := range body.Properties() {
			wrapped.Report(property.Initializer(), "test", "", "", nil)
		}
		want := []string{"original", "keep"}
		if example.suppressed {
			want = want[1:]
		}
		if !slices.Equal(emitted, want) {
			test.Errorf("%s: forwarded %v, want %v", example.body, emitted, want)
		}
	}
}

func TestHonoLocalHandlers(test *testing.T) {
	context := exposureContext(test, `
 import { Hono } from 'hono/tiny';
 import { Other } from 'hono-extra';
 const app = new Hono();
 const other = new Other();
 const handler = () => {};
 let mutable = () => {};
 app.onError(handler);
 app.onError(mutable);
 other.onError(() => {});
 app.onError(() => {});
 `)
	var results []bool
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsArrowFunction(node) {
			results = append(results, IsHonoErrorHandler(node, context))
		}
	})
	if !slices.Equal(results, []bool{true, false, false, true}) {
		test.Errorf("Hono handlers = %v", results)
	}
}
