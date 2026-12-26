package securitybindingsexpress

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const expressAppPath = "/repo/app.ts"
const expressRoutersPath = "/repo/routers.ts"

const expressAppSource = `import express from 'express';
import { ext } from 'ext-pkg';
import { makeRouter, asyncRouter, twoReturns, makeA, makeB } from './routers';
declare const x: string;
declare function providers(): { name: string }[];
const router = express.Router();
const app = express();
router.get('/a', (req, res) => { res.status(200).send('x'); });
console.log('not a registration');
app.use('/api', makeRouter());
app.use('api', makeRouter());
app.use(` + "`/t${x}`" + `, makeRouter());
app.use('/async', asyncRouter());
app.use('/two', twoReturns());
app.use('/ext', ext());
app.use(makeRouter());
function inner() { app.use('/inner', makeRouter()); }
for (const provider of providers()) {
  let selected;
  switch (provider.name) {
    case 'a': selected = makeA(); break;
    case 'b': selected = makeB(); break;
  }
  if (!selected) { continue; }
  app.use('/selected', selected);
}
`

const expressRoutersSource = `import { Router } from 'express';
declare const h: any;
declare const x: boolean;
export function makeRouter() { const r = Router(); r.get('/a', h); return r; }
export async function asyncRouter() { const r = Router(); return r; }
export function twoReturns() { const r = Router(); if (x) return r; return r; }
export function* generatorRouter() { const r = Router(); return r; }
export function letRouter() { let r = Router(); return r; }
export function nestedRouter() { if (x) { const r = Router(); return r; } }
export function expressionRouter() { return Router(); }
export function makeA() { const r = Router(); return r; }
export function makeB() { const r = Router(); return r; }
`

type expressFixture struct {
	app     *ast.SourceFile
	routers *ast.SourceFile
	checker *checker.Checker
	context *model.SecurityRuleContext
}

func newExpressFixture(t *testing.T) *expressFixture {
	t.Helper()
	fileSystem := bundled.WrapFS(vfstest.FromMap(map[string]string{
		expressAppPath:     expressAppSource,
		expressRoutersPath: expressRoutersSource,
	}, true))
	host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
	options := &core.CompilerOptions{Lib: []string{"lib.es2022.d.ts"}, StrictNullChecks: core.TSTrue, Strict: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{expressAppPath, expressRoutersPath}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           host,
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	scan := &rule.Scan{FS: fileSystem, CurrentDirectory: "/repo"}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: fileSystem, Options: options}
	app := program.GetSourceFile(expressAppPath)
	// A stand-in for the library call cache: `express()` and `express.Router()` belong to the express module.
	expressModule, expressDefault, routerMethod := "express", "default", "Router"
	libraryCall := func(call *ast.Node) *model.LibraryCall {
		callee := tsx.Unreparse(call.Expression())
		switch {
		case ast.IsIdentifier(callee) && callee.Text() == "express":
			return &model.LibraryCall{Module: &expressModule, Exported: &expressDefault, Tier: model.LibraryCallTierImport}
		case ast.IsPropertyAccessExpression(callee) && callee.Expression().Text() == "express" && callee.Name().Text() == "Router":
			return &model.LibraryCall{Module: &expressModule, Exported: &expressDefault, Method: &routerMethod, Tier: model.LibraryCallTierImport}
		}
		return nil
	}
	return &expressFixture{
		app:     app,
		routers: program.GetSourceFile(expressRoutersPath),
		checker: typeChecker,
		context: &model.SecurityRuleContext{Context: rule.NewContext(scan, job, app, "security"), LibraryCall: libraryCall},
	}
}

// nodeWithText is the first node of the file, in source order, of the given kind whose text is `text`.
func nodeWithText(file *ast.SourceFile, kind ast.Kind, text string) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && node.Kind == kind && tsx.Text(file, node) == text {
			found = node
		}
	})
	return found
}

func routerFunction(t *testing.T, fixture *expressFixture, name string) *ast.Node {
	t.Helper()
	for _, statement := range tsx.Statements(fixture.routers.AsNode()) {
		if ast.IsFunctionDeclaration(statement) && statement.Name().Text() == name {
			return statement
		}
	}
	t.Fatalf("no function %s in routers.ts", name)
	return nil
}

func TestReturnedRouter(t *testing.T) {
	fixture := newExpressFixture(t)
	for name, returnsRouter := range map[string]bool{
		"makeRouter":       true,
		"makeA":            true,
		"asyncRouter":      false, // an async factory
		"twoReturns":       false, // another return besides the last
		"generatorRouter":  false, // a generator
		"letRouter":        false, // not a const
		"nestedRouter":     false, // the last statement is not a return
		"expressionRouter": false, // returns a call, not an identifier
	} {
		router := ReturnedRouter(routerFunction(t, fixture, name), fixture.checker)
		if (router != nil) != returnsRouter {
			t.Errorf("ReturnedRouter(%s) = %v, want a router: %v", name, router != nil, returnsRouter)
		}
		if router != nil && (!ast.IsVariableDeclaration(router) || router.Name().Text() != "r") {
			t.Errorf("ReturnedRouter(%s) is not the declaration of r", name)
		}
	}
}

func factoryNames(factories []*ast.Node) []string {
	names := []string{}
	for _, factory := range factories {
		names = append(names, factory.Name().Text())
	}
	return names
}

func TestMountedFactories(t *testing.T) {
	fixture := newExpressFixture(t)
	for _, example := range []struct {
		call string
		want []string
	}{
		{"app.use('/api', makeRouter())", []string{"makeRouter"}},
		{"app.use('api', makeRouter())", []string{}},
		{"app.use(`/t${x}`, makeRouter())", []string{"makeRouter"}},
		{"app.use('/async', asyncRouter())", []string{"asyncRouter"}},
		{"app.use('/ext', ext())", []string{}},
		{"app.use(makeRouter())", []string{}},
		{"app.use('/inner', makeRouter())", []string{}},
		{"app.use('/selected', selected)", []string{"makeA", "makeB"}},
	} {
		call := nodeWithText(fixture.app, ast.KindCallExpression, example.call)
		if call == nil {
			t.Fatalf("no call %s", example.call)
		}
		if got := factoryNames(MountedFactories(call, fixture.checker)); !slices.Equal(got, example.want) {
			t.Errorf("MountedFactories(%s) = %v, want %v", example.call, got, example.want)
		}
	}
}

func TestExpressRegistration(t *testing.T) {
	fixture := newExpressFixture(t)
	for _, example := range []struct {
		call string
		want bool
	}{
		{"router.get('/a', (req, res) => { res.status(200).send('x'); })", true},
		{"app.use('/api', makeRouter())", true},
		{"console.log('not a registration')", false},
	} {
		call := nodeWithText(fixture.app, ast.KindCallExpression, example.call)
		if call == nil {
			t.Fatalf("no call %s", example.call)
		}
		if got := IsExpressRegistration(call, fixture.context); got != example.want {
			t.Errorf("IsExpressRegistration(%s) = %v, want %v", example.call, got, example.want)
		}
	}
	routerCall := ExpressRouterFactory(nodeWithText(fixture.app, ast.KindIdentifier, "router"), fixture.context)
	if routerCall == nil || tsx.Text(fixture.app, routerCall) != "express.Router()" {
		t.Errorf("ExpressRouterFactory(router) = %v, want express.Router()", routerCall)
	}
}

func TestIsHttpResponse(t *testing.T) {
	fixture := newExpressFixture(t)
	handler := nodeWithText(fixture.app, ast.KindArrowFunction, "(req, res) => { res.status(200).send('x'); }")
	body := tsx.Statements(handler.Body())[0]
	chain := body.Expression().Expression().Expression() // res.status(200)
	if !strings.HasPrefix(tsx.Text(fixture.app, chain), "res.status") {
		t.Fatalf("unexpected chain %s", tsx.Text(fixture.app, chain))
	}
	if !IsHttpResponse(chain, fixture.context) {
		t.Error("res.status(200) in an express handler is not an HTTP response")
	}
	request := tsx.Parameters(handler)[0].Name()
	if IsHttpResponse(request, fixture.context) {
		t.Error("the request parameter is an HTTP response")
	}
	if IsHttpResponse(nodeWithText(fixture.app, ast.KindIdentifier, "console"), fixture.context) {
		t.Error("console is an HTTP response")
	}
}
