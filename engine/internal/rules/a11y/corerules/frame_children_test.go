package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// Cases of test/accessibility/frame-children.test.ts.

func bundlerJSX(options *core.CompilerOptions) {
	options.Jsx = core.JsxEmitPreserve
	options.Module = core.ModuleKindESNext
	options.ModuleResolution = core.ModuleResolutionKindBundler
}

func wrapperOpening(t *testing.T, project *testprogram.Project, file, tag string) *ast.Node {
	t.Helper()
	sourceFile := project.File(t, file)
	found := testprogram.Find(sourceFile, func(node *ast.Node) bool {
		return ast.IsJsxOpeningElement(node) && testprogram.Text(sourceFile, node.TagName()) == tag
	})
	if found == nil {
		t.Fatalf("no <%s> in %s", tag, file)
	}
	return found
}

func forwardsChildren(t *testing.T, wrapper string, extras map[string]string) bool {
	t.Helper()
	files := map[string]string{
		"entry.tsx":   "import { Wrapper } from \"./wrapper\";\nexport const view = <Wrapper public><iframe /></Wrapper>;",
		"wrapper.tsx": wrapper,
	}
	for name, source := range extras {
		files[name] = source
	}
	project := testprogram.New(t, files, bundlerJSX)
	noProvider := func(*ast.Node, *checker.Checker) bool { return false }
	return proveFrameChildForwarding(wrapperOpening(t, project, "entry.tsx", "Wrapper"), project.Checker, noProvider)
}

func TestFrameChildForwardingThroughImportedFunctionsAndErrorBoundary(t *testing.T) {
	wrapper := strings.Join([]string{
		`import { Boundary } from "./boundary";`,
		`export function Wrapper(props) { return props.public ? <Public {...props} /> : null; }`,
		`const Public = ({ ignored = false, ...forwarded }) => <Boundary><Main {...forwarded} /></Boundary>;`,
		`function Main(props) { return <main>{props.children}</main>; }`,
	}, "\n")
	boundary := strings.Join([]string{
		`import React from "react";`,
		`export class Boundary extends React.Component {`,
		`constructor(props) { super(props); this.state = { error: null }; }`,
		`render() { if (this.state.error) return <p>Failed</p>; return this.props.children; }`,
		`}`,
	}, "\n")
	if !forwardsChildren(t, wrapper, map[string]string{"boundary.tsx": boundary}) {
		t.Error("forwarding through the boundary is not proven")
	}
	if !forwardsChildren(t, "export const Wrapper = ({ children }) => state ? <section>{children}</section> : <>{children}</>;", nil) {
		t.Error("the same child in both arms is not proven")
	}
}

func TestFrameChildForwardingIsNotProvenForLostOrRewrittenChildren(t *testing.T) {
	for _, wrapper := range []string{
		`export const Wrapper = ({ children }) => state ? <section>{children}</section> : null;`,
		`export const Wrapper = ({ children }) => <External>{children}</External>;`,
		`export const Wrapper = ({ children }) => <section aria-hidden="true">{children}</section>;`,
		`export const Wrapper = (props) => { mutate(props); return <div>{props.children}</div>; };`,
		`export const Wrapper = (props) => { props.children = null; return <div>{props.children}</div>; };`,
		`export const Wrapper = ({ children }) => { mutate(children); return <div>{children}</div>; };`,
		`export const Wrapper = ({ blocked = false, children }) => { blocked = true; return blocked ? null : <main>{children}</main>; };`,
		`export function Wrapper({ hidden, children }) { return hidden ? null : <main>{children}</main>; } Wrapper.defaultProps = { hidden: true };`,
		`export const Wrapper = (props) => <main {...props}> </main>;`,
	} {
		if forwardsChildren(t, wrapper, nil) {
			t.Errorf("proven: %s", wrapper)
		}
	}
}

func TestFrameChildForwardingTrustsOnlyTheExactUnpatchedProviderBinding(t *testing.T) {
	const imported = `import { KBarProvider } from "kbar"; const content = <KBarProvider><iframe /></KBarProvider>;`
	manifest := `{"dependencies":{"kbar":"0.1.0-beta.36"}}`
	lock := strings.Join([]string{
		`"kbar@npm:0.1.0-beta.36":`,
		`  version: 0.1.0-beta.36`,
		`  resolution: "kbar@npm:0.1.0-beta.36"`,
	}, "\n")
	installed := func(version string) string {
		return `{"name":"kbar","version":"` + version + `","types":"index.d.ts"}`
	}
	withInstall := map[string]string{
		"node_modules/kbar/index.d.ts":   "export declare const KBarProvider: unknown;",
		"node_modules/kbar/package.json": installed("0.1.0-beta.36"),
	}
	for _, test := range []struct {
		name    string
		changes map[string]string
		proven  bool
	}{
		{"pinned", nil, true},
		{"required binding", map[string]string{
			"Wrapper.tsx": strings.Replace(imported, `import { KBarProvider } from "kbar";`, `const { KBarProvider } = require("kbar");`, 1),
		}, false},
		{"installed pin", withInstall, true},
		{"other installed version", map[string]string{
			"node_modules/kbar/index.d.ts":   withInstall["node_modules/kbar/index.d.ts"],
			"node_modules/kbar/package.json": installed("0.1.0-beta.35"),
		}, false},
		{"patched lockfile", map[string]string{"yarn.lock": lock + "\n\"patch:kbar@npm:0.1.0-beta.36\":\n"}, false},
		{"version range", map[string]string{"package.json": strings.Replace(manifest, "0.1.0", "^0.1.0", 1)}, false},
	} {
		files := map[string]string{"package.json": manifest, "yarn.lock": lock, "Wrapper.tsx": imported}
		for name, source := range test.changes {
			files[name] = source
		}
		project := testprogram.New(t, files, bundlerJSX)
		state := &frameSpreadState{fileSystem: project.FS, program: project.Program, typeChecker: project.Checker,
			projectPackages: map[string]bool{}}
		opening := wrapperOpening(t, project, "Wrapper.tsx", "KBarProvider")
		if got := proveFrameChildForwarding(opening, project.Checker, knownProvider(state)); got != test.proven {
			t.Errorf("%s: proven %v", test.name, got)
		}
	}
}
