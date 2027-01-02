package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type specFileSystem struct {
	vfs.FS
	scan rule.Scan
}

func (system *specFileSystem) LoadwiseScan() *rule.Scan { return &system.scan }

func TestSpecGlobsStayWithinScan(t *testing.T) {
	const pattern = "**/*.unit.spec.ts"
	files := &specFileSystem{}
	first := specGlob(files, pattern)
	if first != specGlob(files, pattern) || first == specGlob(&specFileSystem{}, pattern) {
		t.Fatal("expected exactly one matcher per scan")
	}
}

const angularWorkspaceWithList = `{"projects":{"client":{"root":"","sourceRoot":"src","architect":{"test":{"builder":"@angular-devkit/build-angular:karma","options":{"include":["src/app/listed.spec.ts","**/*.unit.spec.ts"]}}}}}}`

func focusedReasons(t *testing.T, files map[string]string, file, code string) []string {
	t.Helper()
	fileSystem := vfstest.FromMap(files, true)
	reasons := []string{}
	for _, finding := range CheckTypeSafetyHygiene(fileSystem, parseTypeScript(code, "/project/"+file), file) {
		if finding.RuleID() == "focused-test-committed" {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	return reasons
}

func TestFocusedSpecOutsideAngularIncludeList(t *testing.T) {
	const code = `describe('a', () => { fit('b', () => {}); });`
	for _, test := range []struct {
		name, workspace, manifest, extra, file string
		hidden                                 bool
	}{
		{name: "not listed", file: "src/app/legacy.spec.ts", hidden: true},
		{name: "Karma executor excludes spec", workspace: strings.ReplaceAll(angularWorkspaceWithList, "builder", "executor"), file: "src/app/legacy.spec.ts", hidden: true},
		{name: "unit-test executor includes spec", workspace: strings.NewReplacer("builder", "executor", ":karma", ":unit-test").Replace(angularWorkspaceWithList), file: "src/app/listed.spec.ts"},
		{name: "unknown executor overrides builder", workspace: strings.ReplaceAll(angularWorkspaceWithList, `"builder"`, `"executor":"custom:runner","builder"`), file: "src/app/legacy.spec.ts"},
		{name: "listed", file: "src/app/listed.spec.ts"},
		{name: "listed folder", workspace: strings.ReplaceAll(angularWorkspaceWithList, "src/app/listed.spec.ts", "src/app"), file: "src/app/legacy.spec.ts"},
		{name: "matched by a glob", file: "src/app/save.unit.spec.ts"},
		{name: "no list", workspace: `{"projects":{"client":{"architect":{"test":{"builder":"@angular-devkit/build-angular:karma","options":{}}}}}}`, file: "src/app/legacy.spec.ts"},
		{name: "main script loads specs", workspace: `{"projects":{"client":{"architect":{"test":{"builder":"@angular-devkit/build-angular:karma","options":{"main":"src/test.ts","include":["src/app/listed.spec.ts"]}}}}}}`, file: "src/app/legacy.spec.ts"},
		{name: "another runner", extra: "jest.config.js", file: "src/app/legacy.spec.ts"},
		{name: "script includes specs", manifest: `{"scripts":{"test:one":"ng test --include src/app/legacy.spec.ts"}}`, file: "src/app/legacy.spec.ts"},
		{name: "end-to-end spec outside the sources", file: "e2e/src/app.e2e-spec.ts"},
		{name: "unit-named spec outside the sources", file: "e2e/src/login.spec.ts"},
		{name: "component spec of another runner", file: "src/app/save.cy.ts"},
		{name: "script starts another runner", manifest: `{"scripts":{"test:old":"mocha -r ts-node/register src/**/*.spec.ts"}}`, file: "src/app/legacy.spec.ts"},
		{name: "list names the source file", workspace: strings.ReplaceAll(angularWorkspaceWithList, "listed.spec.ts", "legacy.ts"), file: "src/app/legacy.spec.ts"},
		{name: "list climbs out of its folder", workspace: strings.ReplaceAll(angularWorkspaceWithList, "src/app/listed.spec.ts", "../src/app/*.spec.ts"), file: "src/app/legacy.spec.ts"},
	} {
		files := map[string]string{"/project/angular.json": angularWorkspaceWithList, "/project/package.json": "{}"}
		if test.workspace != "" {
			files["/project/angular.json"] = test.workspace
		}
		if test.manifest != "" {
			files["/project/package.json"] = test.manifest
		}
		if test.extra != "" {
			files["/project/"+test.extra] = "export default {}"
		}
		reasons := focusedReasons(t, files, test.file, code)
		if len(reasons) != 1 || (reasons[0] != "") != test.hidden {
			t.Errorf("%s: reasons = %q, want one with hidden = %v", test.name, reasons, test.hidden)
		}
	}
}

func TestFocusedSpecRunByTheRepositoryAboveTheWorkspace(t *testing.T) {
	const code = `describe('a', () => { fit('b', () => {}); });`
	files := map[string]string{"/project/client/angular.json": angularWorkspaceWithList, "/project/client/package.json": "{}", "/project/package.json": "{}"}
	if reasons := focusedReasons(t, files, "client/src/app/legacy.spec.ts", code); len(reasons) != 1 || reasons[0] == "" {
		t.Errorf("nested workspace: reasons = %q, want one hidden", reasons)
	}
	files["/project/jest.config.js"] = "module.exports = {}"
	if reasons := focusedReasons(t, files, "client/src/app/legacy.spec.ts", code); len(reasons) != 1 || reasons[0] != "" {
		t.Errorf("runner at the top: reasons = %q, want one visible", reasons)
	}
}

func TestFocusedNameAndHelperMode(t *testing.T) {
	files := map[string]string{"/project/package.json": "{}"}
	for _, test := range []struct {
		name, code string
		reported   int
		hidden     bool
	}{
		{name: "own function", code: "const fit = (name) => measure(name);\nit('a', () => { fit('label'); });"},
		{name: "alias of a runner", code: "const fit = it.only;\nfit('a', () => {});", reported: 1},
		{name: "wrapper of a focused test", code: "function fit(name, body) { it.only(name, body); }\nfit('a', () => {});", reported: 2},
		{name: "wrapper of an imported helper", code: "import { focusIn } from './helpers';\nconst fit = (name, body) => focusIn(name, body);\nfit('a', () => {});", reported: 1},
		{name: "mode copied to a local", code: "export function run(...args) { let type; type = args[1]; if (type === 'only') { test.only(args[0], body); } }", reported: 1, hidden: true},
		{name: "mode of the module", code: "import { mode } from './settings';\nif (mode === 'only') { test.only('a', body); }", reported: 1},
		{name: "unrelated callback parameter", code: "import { mode } from './settings'; describe('a', () => { modes.map(mode => mode.name); if (mode === 'only') test.only('a', body); });", reported: 1},
		{name: "unrelated block local", code: "import { mode } from './settings'; describe('a', () => { if (debug) { const mode = read(); log(mode); } if (mode === 'only') test.only('a', body); });", reported: 1},
		{name: "captured destructured parameter", code: "export function run({ mode }) { describe('a', () => { if (mode === 'only') test.only('a', body); }); }", reported: 1, hidden: true},
		{name: "jasmine", code: "describe('a', () => { fit('b', () => {}); });", reported: 1},
		{name: "helper mode", code: "export function run(name, type?: 'skip' | 'only') { if (type === 'only') { test.only(name, body); } }", reported: 1, hidden: true},
		{name: "mode given in the file", code: "function run(name, type) { if (type === 'only') { test.only(name, body); } }\nrun('a', 'only');", reported: 1},
		{name: "other condition", code: "if (process.env.DEBUG) { test.only('a', body); }", reported: 1},
	} {
		reasons := focusedReasons(t, files, "src/a.spec.ts", test.code)
		if len(reasons) != test.reported || test.reported == 1 && (reasons[0] != "") != test.hidden {
			t.Errorf("%s: reasons = %q, want %d with hidden = %v", test.name, reasons, test.reported, test.hidden)
		}
	}
}

func TestLargeHarnessCatalogAndNamedReplacer(t *testing.T) {
	long := strings.Repeat("check(1);\n", 700)
	entries := strings.Repeat("    \"Save\": \"Speichern\",\n", 700)
	manifest := `{"scripts":{"test:unit":"node tools/check.mjs && node --test tools/test-edition.mjs","build":"node tools/test-build.mjs"}}`
	for _, test := range []struct {
		name, file, code string
		hidden           bool
	}{
		{"harness of the test script", "tools/test-edition.mjs", long, true},
		{"harness of another script", "tools/test-build.mjs", long, false},
		{"check run by the test script", "tools/check.mjs", long, false},
		{"registered catalog", "src/de.js", "import { register } from './i18n.js'\nregister('de', {\n" + entries + "})", true},
		{"global catalog", "src/nl.js", "(function (global) {\n global.all = global.all || {};\n global.all['nl'] = {\n" + entries + "};\n})(window);", true},
		{"table with behaviour", "src/it.js", "register('it', {\n" + entries + "    title: () => 1 })", false},
		{"catalog beside code", "src/fr.js", "register('fr', {\n" + entries + "});\nfunction translate(key) { return key; }", false},
		{"catalog set on a named global", "src/pl.js", "window['i18n'] = window['i18n'] || {};\nwindow['i18n'].pl = {\n" + entries + "};", true},
		{"catalog at the end of a chain with code", "src/page.js", "app.controller('page', function () {\n" + long + "}).constant('texts', { title: 'Page' });", false},
		{"catalog given to a function written here", "src/run.js", "import './setup.js';\n(function (texts) {\n" + long + "})({ title: 'Page' });", false},
		{"one long template", "src/view.js", "app.component('page', { name: 'page', template: `" + strings.Repeat("<p>text</p>\n", 700) + "` });", false},
	} {
		files := vfstest.FromMap(map[string]string{"/project/package.json": manifest}, true)
		findings := CheckSizeLimits(files, parseTypeScript(test.code, "/project/"+test.file), test.file, nil, nil)
		if len(findings) != 1 || findings[0].RuleID() != "large-module" || (findings[0].String("contextualReason") != "") != test.hidden {
			t.Errorf("%s: findings = %v, want one with hidden = %v", test.name, findings, test.hidden)
		}
	}
	const link = "const link = function (whole, a, b, c, d, e) { return a; };\n"
	for _, test := range []struct {
		name, code string
		hidden     bool
	}{
		{"named replacer", link + "const pattern = /(a)/g;\ntext.replace(pattern, link);", true},
		{"also called", link + "text.replace(/(a)/g, link);\nlink(1, 2, 3, 4, 5, 6);", false},
		{"replace method of another object", link + "cache.replace('key', link);", false},
		{"library event", "client.on('keyboard-interactive', function redo(a, b, c, d, e, f) { redo(a, b, c, d, e, f); });", true},
	} {
		files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
		findings := CheckSizeLimits(files, parseTypeScript(test.code, "/project/src/a.js"), "src/a.js", nil, nil)
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != test.hidden {
			t.Errorf("%s: findings = %v, want one with hidden = %v", test.name, findings, test.hidden)
		}
	}
}
