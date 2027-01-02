package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The discovery and planning cases of test/shared/workspaces.test.ts, with its expected values.

const (
	strictTsconfig = `{"compilerOptions":{"strict":true},"include":["*.ts"]}`
	quietSource    = "export const quiet = 1;\n"
	commonJsSource = "module.exports = 1;\n"
)

func typedPackage(files map[string]string, directory string, name string) map[string]string {
	files[directory+"/package.json"] = `{"name":"` + name + `"}`
	files[directory+"/tsconfig.json"] = strictTsconfig
	files[directory+"/index.ts"] = quietSource
	return files
}

func monorepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, files)
	return root
}

func gitInit(t *testing.T, root string) {
	t.Helper()
	command := exec.Command("git", "init", "-q")
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, output)
	}
}

func testPlanner(root string, options Options) *planner {
	options.Project, options.Lister = root, newSystemLister(root)
	return newPlanner(root, options)
}

func relativeTo(root string, paths []string) []string {
	relative := []string{}
	for _, path := range paths {
		relative = append(relative, relativePosix(root, path))
	}
	return relative
}

func discoveredNames(root string, selectors ...string) (names []string, err error) {
	err = run(func() {
		for _, pkg := range testPlanner(root, Options{}).discoverWorkspaces(root, selectors).packages {
			names = append(names, pkg.Name)
		}
	})
	return names, err
}

func checkNames(t *testing.T, label string, root string, selectors []string, want []string) {
	t.Helper()
	got, err := discoveredNames(root, selectors...)
	slices.Sort(got)
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%s: %q (%v), want %q", label, got, err, want)
	}
}

func checkFailure(t *testing.T, label string, root string, selectors []string, pattern string) {
	t.Helper()
	got, err := discoveredNames(root, selectors...)
	if err == nil || !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Errorf("%s: %q, error %v, want %s", label, got, err, pattern)
	}
}

func TestDeclaredWorkspaceGlobs(t *testing.T) {
	for _, test := range []struct {
		label    string
		manifest map[string]string
		packages map[string]string
		want     []string
	}{
		{"array", map[string]string{"package.json": `{"workspaces":["apps/*","libs/**"]}`},
			map[string]string{"apps/api": "api", "libs/shared/deep": "deep", "other/ignored": "ignored"}, []string{"api", "deep"}},
		{"object", map[string]string{"package.json": `{"workspaces":{"packages":["pkgs/*"]}}`},
			map[string]string{"pkgs/a": "a"}, []string{"a"}},
		{"quoted block key", map[string]string{"pnpm-workspace.yaml": "'packages':\n  - apps/*"},
			map[string]string{"apps/web": "web"}, []string{"web"}},
		{"quoted flow key", map[string]string{"pnpm-workspace.yaml": `"packages": [apps/*]`},
			map[string]string{"apps/web": "web"}, []string{"web"}},
		{"re-included and quoted", map[string]string{"pnpm-workspace.yaml": "packages: # members\n  - 'pkgs/*'\n  - '!pkgs/*'\n  - 'pkgs/it''s #1' # comment\n  - \"pkgs/\\u0061\""},
			map[string]string{"pkgs/it's #1": "first", "pkgs/a": "second", "pkgs/b": "excluded"}, []string{"first", "second"}},
		{"recursive", map[string]string{"package.json": `{"workspaces":["packages/` + strings.Repeat("**/", 30) + `*"]}`},
			map[string]string{"packages/a/b/c/d/e/f/g/h": "nested"}, []string{"nested"}},
		{"hash", map[string]string{"pnpm-workspace.yaml": "packages:\n  - packages/a#b   # selected\n"},
			map[string]string{"packages/a#b": "selected"}, []string{"selected"}},
		{"flow hashes and comments", map[string]string{"pnpm-workspace.yaml": "packages: # members\n  [packages/a#b, apps/* # note, ignored/*\n  ]\n"},
			map[string]string{"packages/a#b": "selected", "apps/web": "web", "ignored/other": "other"}, []string{"selected", "web"}},
		{"negation", map[string]string{"package.json": `{"name":"root"}`, "pnpm-workspace.yaml": "# comment\npackages:\n  - 'packages/*'\n  - \"!packages/skip\"\ncatalog:\n  - 'ignored/*'\n"},
			map[string]string{"packages/keep": "keep", "packages/skip": "skip", "ignored/x": "x"}, []string{"keep"}},
		{"same indentation", map[string]string{"pnpm-workspace.yaml": "packages:\n- 'packages/*'\n- '!packages/skip'\nonlyBuiltDependencies:\n- unrelated\n"},
			map[string]string{"packages/api": "api", "packages/skip": "skip", "unrelated": "unrelated"}, []string{"api"}},
		{"inline flow", map[string]string{"pnpm-workspace.yaml": "packages: [\"packages/*\", '!packages/skip', \"special folders/*\", \"comma,group/*\"] # comment\n"},
			map[string]string{"packages/keep": "keep", "packages/skip": "skip", "special folders/one": "one", "comma,group/two": "two", "ignored/three": "three"},
			[]string{"keep", "one", "two"}},
		{"quoted numbers", map[string]string{"pnpm-workspace.yaml": `packages: ["0x2a", '0o52', 0X2B]`},
			map[string]string{"0x2a": "hex", "0o52": "octal", "0X2B": "upper-x"}, []string{"hex", "octal", "upper-x"}},
		{"dotted", map[string]string{"pnpm-workspace.yaml": "packages: [.1.2]"},
			map[string]string{".1.2": "dotted"}, []string{"dotted"}},
	} {
		files := test.manifest
		for directory, name := range test.packages {
			typedPackage(files, directory, name)
		}
		checkNames(t, test.label, monorepo(t, files), nil, test.want)
	}
}

func TestOverlappingWorkspacePathsOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths")
	}
	for _, test := range []struct {
		pattern string
		want    []string
	}{
		{"packages/web", []string{"web"}},
		{"!packages/web", nil},
	} {
		files := map[string]string{"package.json": `{"workspaces":["packages/*","` + test.pattern + `"]}`}
		root := monorepo(t, typedPackage(files, "packages/Web", "web"))
		checkNames(t, test.pattern, root, nil, test.want)
	}
}

func TestInvalidWorkspaceDeclarations(t *testing.T) {
	pnpm := func(text string) map[string]string { return map[string]string{"pnpm-workspace.yaml": text} }
	cases := []struct {
		files   map[string]string
		pattern string
	}{
		{pnpm("packages:\n  - \"pkgs/\\q\""), "Invalid quoted workspace glob"},
		{pnpm("packages:\n  - true\n"), "Invalid unquoted workspace glob"},
		{pnpm("'packages': apps/*"), "Unsupported packages list"},
		{pnpm("packages:\n  -\n  - apps/*"), "Unsupported packages list"},
		{pnpm("packages:\n  - # empty\n  - apps/*"), "Unsupported packages list"},
		{pnpm("packages:\n  nested:\n    - apps/*"), "Unsupported packages list"},
		{map[string]string{"package.json": `{"workspaces":`}, `Invalid JSON in .*package\.json`},
		{map[string]string{"package.json": `{"workspaces":[42]}`}, `workspaces.*package\.json.*non-empty strings`},
	}
	for _, manifest := range []string{"packages: package", `packages: ["packages/*"`, "packages: [42]", `packages: [""]`} {
		cases = append(cases, struct {
			files   map[string]string
			pattern string
		}{pnpm(manifest), `packages.*pnpm-workspace\.yaml`})
	}
	for _, entry := range []string{"packages/*: ignored", "packages/*:", "? packages/*", "0x2a", "0xAB", "0o52", ".12", "+.12", "-.12", "1.2e3"} {
		cases = append(cases, struct {
			files   map[string]string
			pattern string
		}{pnpm("packages: [" + entry + "]"), "Invalid packages flow sequence"})
	}
	for _, test := range cases {
		root := monorepo(t, typedPackage(test.files, "packages/api", "api"))
		checkFailure(t, test.pattern, root, nil, test.pattern)
	}
}

func TestBlankWorkspaceSelectorDoesNotSelectCaller(t *testing.T) {
	files := typedPackage(map[string]string{"package.json": `{"workspaces":["packages/*"]}`}, "packages/app", "app")
	root := monorepo(t, typedPackage(files, "packages/other", "other"))
	caller := filepath.Join(root, "packages", "app")
	for _, selectors := range [][]string{{""}, {"other", ""}, {" \t "}} {
		folders, err := SelectedDirectoriesFrom(caller, root, selectors)
		if err == nil || err.Error() != "--workspace needs a name." || len(folders) != 0 {
			t.Errorf("selectors %q: folders %q, error %v", selectors, folders, err)
		}
	}
	folders, err := SelectedDirectoriesFrom(caller, root, []string{".", "../other"})
	if err != nil || !slices.Equal(folders, []string{"packages/app", "packages/other"}) {
		t.Errorf("explicit relative paths: folders %q, error %v", folders, err)
	}
}

func TestUnscopedWorkspaceAliases(t *testing.T) {
	files := typedPackage(map[string]string{"package.json": `{"workspaces":["packages/*","alias"]}`}, "packages/app", "@org/web")
	root := monorepo(t, files)
	if err := os.Symlink(filepath.Join(root, "packages", "app"), filepath.Join(root, "alias")); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	checkNames(t, "one package", root, []string{"web"}, []string{"@org/web", "@org/web"})
	writeFixture(t, root, typedPackage(map[string]string{}, "packages/other", "@org/web"))
	checkFailure(t, "two packages", root, []string{"web"}, "--workspace web matches no workspace package")
}

func TestWorkspaceSelectors(t *testing.T) {
	files := typedPackage(map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/broken/package.json": "{malformed manifest"}, "packages/app", "app")
	root := monorepo(t, typedPackage(files, "packages/other", "other"))
	checkNames(t, "selected manifest only", root, []string{"./packages/app"}, []string{"app"})
	checkFailure(t, "malformed selected manifest", root, []string{"./packages/broken"}, "Invalid JSON in .*broken")
	checkFailure(t, "unknown", root, []string{"missing"}, "--workspace missing matches no workspace package")

	files = typedPackage(map[string]string{"package.json": `{"workspaces":["packages/*","web"]}`, "packages/broken/package.json": "{malformed sibling workspace"}, "packages/app", "web")
	root = monorepo(t, typedPackage(files, "web", "legacy-web"))
	if got, err := discoveredNames(root, "web"); err != nil || !slices.Equal(got, []string{"web", "legacy-web"}) {
		t.Errorf("name and folder: %q %v", got, err)
	}
	checkNames(t, "explicit folder", root, []string{"./web"}, []string{"legacy-web"})
	outside := monorepo(t, map[string]string{"package.json": "{malformed external workspace"})
	checkFailure(t, "outside", root, []string{outside}, "must stay within the configured project")

	files = map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/Web/package.json": `{"name":"web-pkg"}`,
		"packages/Web/tsconfig.json": "{}", "packages/Web/index.ts": quietSource}
	root = monorepo(t, files)
	checkNames(t, "by name", root, []string{"web-pkg"}, []string{"web-pkg"})
	checkNames(t, "by folder", root, []string{"./packages/Web"}, []string{"web-pkg"})
	if _, err := os.Stat(filepath.Join(root, "packages", "web")); err == nil {
		checkNames(t, "other case", root, []string{"./packages/web"}, []string{"web-pkg"})
	} else {
		checkFailure(t, "other case", root, []string{"./packages/web"}, "matches no workspace package")
	}
}

type plannedWorkspace struct {
	configs, standalone, skipped []string
}

// checkPlan compares the workspace target with the wanted folders, relative to root; a nil want means no target.
func checkPlan(t *testing.T, label string, root string, options Options, want *plannedWorkspace) {
	t.Helper()
	var target *Workspace
	if err := run(func() { target = testPlanner(root, options).workspaceTarget() }); err != nil {
		t.Errorf("%s: %v", label, err)
		return
	}
	if target == nil || want == nil {
		if (target == nil) != (want == nil) {
			t.Errorf("%s: target %+v, want %+v", label, target, want)
		}
		return
	}
	for part, lists := range map[string][2][]string{
		"configs":    {relativeTo(root, target.Configs), want.configs},
		"standalone": {relativeTo(root, target.StandaloneFiles), want.standalone},
		"skipped":    {relativeTo(root, target.SkippedSources), want.skipped},
	} {
		if lists[1] != nil && !slices.Equal(lists[0], lists[1]) {
			t.Errorf("%s %s: %q, want %q", label, part, lists[0], lists[1])
		}
	}
}

func TestConfiglessFoldersInWorkspaceGlobs(t *testing.T) {
	root := monorepo(t, map[string]string{
		"package.json":                   `{"main":"src/util/index.ts","workspaces":["src/*","packages/*"]}`,
		"src/util/index.ts":              quietSource,
		"packages/app/package.json":      `{"main":"src/util/index.ts","workspaces":["src/*"]}`,
		"packages/app/src/util/index.ts": quietSource,
	})
	source := "packages/app/src/util/index.ts"
	checkPlan(t, "selected", root, Options{Workspaces: []string{"packages/app"}, Fix: true},
		&plannedWorkspace{standalone: []string{source}, skipped: []string{}})
	checkPlan(t, "whole", root, Options{Fix: true},
		&plannedWorkspace{standalone: []string{"src/util/index.ts", source}, skipped: []string{}})
}

func TestInferredProjectsUnderAppsAndServices(t *testing.T) {
	files := map[string]string{".gitignore": "services/ignored/\n"}
	for _, directory := range []string{"apps/frontend", "services/api", "services/vendor", "services/ignored", "examples/unrelated"} {
		files[directory+"/tsconfig.json"] = strictTsconfig
		files[directory+"/index.ts"] = quietSource
	}
	root := monorepo(t, files)
	gitInit(t, root)
	checkPlan(t, "inferred", root, Options{}, &plannedWorkspace{configs: []string{"apps/frontend", "services/api"}})
	checkPlan(t, "fix", root, Options{Fix: true}, nil)
	writeFixture(t, root, map[string]string{"loadwise.config.json": "{}"})
	checkPlan(t, "project policy", root, Options{}, nil)
	writeFixture(t, root, map[string]string{"tsconfig.json": `{"files":[]}`})
	checkPlan(t, "root config", root, Options{}, nil)

	files = map[string]string{"package.json": "{}", "root.ts": quietSource}
	for _, directory := range []string{"apps/one", "services/two", "examples/other"} {
		files[directory+"/tsconfig.json"] = strictTsconfig
		files[directory+"/index.ts"] = quietSource
	}
	root = monorepo(t, files)
	gitInit(t, root)
	checkPlan(t, "loose sources", root, Options{},
		&plannedWorkspace{standalone: []string{"root.ts"}, skipped: []string{"examples/other/index.ts"}})
}

func TestRootConfigsBesideWorkspacePackages(t *testing.T) {
	files := map[string]string{
		"package.json":                        `{"workspaces":["packages/*","tools/*"]}`,
		"jsconfig.json":                       `{"compilerOptions":{"checkJs":true},"exclude":["packages"]}`,
		"root.js":                             commonJsSource,
		"packages/plain/package.json":         `{"name":"plain"}`,
		"packages/plain/index.js":             commonJsSource,
		"packages/nested/package.json":        `{"name":"nested"}`,
		"packages/nested/tools/tsconfig.json": strictTsconfig,
		"packages/nested/tools/index.ts":      quietSource,
	}
	typedPackage(files, "packages/typed", "typed")
	checkPlan(t, "left out by the root", monorepo(t, typedPackage(files, "tools/covered", "covered")), Options{}, &plannedWorkspace{
		configs:    []string{"", "packages/typed/tsconfig.json", "tools/covered/tsconfig.json"},
		standalone: []string{"packages/plain/index.js"}, skipped: []string{},
	})

	checkPlan(t, "excluded configless packages", monorepo(t, map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "tsconfig.json": `{"include":["**/*.ts"],"exclude":["packages"]}`,
		"root.ts": quietSource, "root.js": commonJsSource,
		"packages/plain/package.json": `{"name":"plain"}`, "packages/plain/index.js": commonJsSource,
	}), Options{}, &plannedWorkspace{standalone: []string{"packages/plain/index.js"}})

	files = typedPackage(map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "tsconfig.json": `{"include":["**/*.ts"]}`,
		"packages/scripts/package.json": `{"name":"scripts"}`, "packages/scripts/index.js": commonJsSource,
		"packages/empty/package.json": `{"name":"empty"}`, "packages/empty/tsconfig.json": `{"include":["src/**/*.ts"]}`,
	}, "packages/typed", "typed")
	checkPlan(t, "covering", monorepo(t, files), Options{}, nil)
	checkPlan(t, "referencing", monorepo(t, typedPackage(map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "tsconfig.json": `{"files":[],"references":[{"path":"packages/typed"}]}`,
	}, "packages/typed", "typed")), Options{}, nil)
}

func TestSubFolderConfigsInConfiglessPackages(t *testing.T) {
	root := monorepo(t, map[string]string{
		"package.json":                         `{"workspaces":["packages/*"]}`,
		"packages/plugin/package.json":         `{"name":"plugin"}`,
		"packages/plugin/index.js":             commonJsSource,
		"packages/plugin/admin/tsconfig.json":  strictTsconfig,
		"packages/plugin/admin/index.ts":       quietSource,
		"packages/plugin/server/jsconfig.json": `{"compilerOptions":{"checkJs":true}}`,
		"packages/plugin/server/index.js":      commonJsSource,
		"packages/plugin/tools/tsconfig.json":  strictTsconfig,
		"packages/plugin/tools/index.ts":       quietSource,
	})
	checkPlan(t, "admin and server", root, Options{}, &plannedWorkspace{
		configs:    []string{"packages/plugin/admin/tsconfig.json", "packages/plugin/server/jsconfig.json"},
		standalone: []string{"packages/plugin/index.js"}, skipped: []string{"packages/plugin/tools/index.ts"},
	})

	publisher := typedPackage(map[string]string{
		"package.json": `{"name":"publisher","main":"lib/index.js","workspaces":["packages/*"]}`,
		"lib/index.js": commonJsSource, "lib/nested/tsconfig.json": strictTsconfig, "lib/nested/index.ts": quietSource,
	}, "packages/typed", "typed")
	checkPlan(t, "publishing root", monorepo(t, publisher), Options{},
		&plannedWorkspace{standalone: []string{"lib/index.js"}, skipped: []string{"lib/nested/index.ts"}})

	mixed := typedPackage(map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "packages/mixed/package.json": `{"name":"mixed"}`,
		"packages/mixed/index.ts": quietSource, "packages/mixed/nested/tsconfig.json": strictTsconfig,
		"packages/mixed/nested/caller.ts": quietSource,
	}, "packages/safe", "safe")
	checkPlan(t, "incomplete package", monorepo(t, mixed), Options{Workspaces: []string{"mixed"}},
		&plannedWorkspace{standalone: []string{"packages/mixed/index.ts"}, skipped: []string{"packages/mixed/nested/caller.ts"}})
}

func TestWorkspaceCoverageCountsOnlyInScopeConfigSkips(t *testing.T) {
	root := monorepo(t, typedPackage(map[string]string{
		"package.json":                        `{"workspaces":["packages/*"]}`,
		"packages/group/package.json":         `{"name":"group","main":"index.ts","workspaces":["children/*"]}`,
		"packages/group/index.ts":             quietSource,
		"packages/group/nested/tsconfig.json": strictTsconfig,
		"packages/group/nested/component.tsx": quietSource,
	}, "packages/group/children/child", "child"))
	options := Options{Workspaces: []string{"group"}}
	target := testPlanner(root, options).workspaceTarget()
	if !target.scriptsLeftOut || !target.componentsLeftOut {
		t.Fatal("missing coverage for an unchecked component in the selected package")
	}
	options.IsChanged = func(file string) bool { return filepath.Base(file) != "component.tsx" }
	target = testPlanner(root, options).workspaceTarget()
	if target.scriptsLeftOut || target.componentsLeftOut {
		t.Fatal("an unchanged component and a separate nested workspace are outside the requested scope")
	}
}

func TestSourcesOfConfiglessPackages(t *testing.T) {
	workspaces := `{"workspaces":["packages/*"]}`
	hasSources := func(files map[string]string) bool {
		root := monorepo(t, files)
		return testPlanner(root, Options{}).hasWorkspaceSources(root)
	}
	if !hasSources(map[string]string{"package.json": workspaces, "packages/plugin/package.json": `{"name":"plugin"}`,
		"packages/plugin/admin/tsconfig.json": strictTsconfig, "packages/plugin/admin/index.ts": quietSource}) {
		t.Error("admin-only sources count")
	}
	if hasSources(map[string]string{"package.json": workspaces, "packages/plugin/package.json": `{"name":"plugin"}`,
		"packages/plugin/tools/tsconfig.json": strictTsconfig, "packages/plugin/tools/index.ts": quietSource,
		"packages/plugin/server/tsconfig.json": strictTsconfig}) {
		t.Error("another folder's config and a config-only server folder have no sources")
	}

	root := monorepo(t, map[string]string{
		"jsconfig-package/package.json": `{"name":"js"}`, "jsconfig-package/src/jsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./*"]}}}`,
		"jsconfig-package/src/index.js": commonJsSource,
		"ignored-package/package.json":  `{"name":"ignored"}`, "ignored-package/.gitignore": "src/tsconfig.json\n",
		"ignored-package/src/tsconfig.json": strictTsconfig, "ignored-package/src/index.ts": quietSource,
		"plain-package/package.json": `{"name":"plain"}`, "plain-package/index.js": commonJsSource,
	})
	gitInit(t, root)
	for folder, count := range map[string]int{"jsconfig-package": 0, "ignored-package": 0, "plain-package": 1} {
		if got := testPlanner(root, Options{}).configlessSources(filepath.Join(root, folder)); len(got) != count {
			t.Errorf("%s: %q", folder, got)
		}
	}

	root = monorepo(t, map[string]string{"package.json": "{}", "src/first/a.ts": "", "src/first/b.ts": "", "src/second/c.ts": ""})
	list := func(string, []string) []string {
		return []string{"src/first/a.ts", "src/first/b.ts", "src/second/c.ts"}
	}
	counts := func() [2]int {
		coverage := testPlanner(root, Options{}).configlessCoverage(root, list)
		return [2]int{len(coverage.sources), len(coverage.skippedSources)}
	}
	before := counts()
	writeFixture(t, root, map[string]string{"src/jsconfig.json": "{}"})
	added := counts()
	if err := os.Remove(filepath.Join(root, "src", "jsconfig.json")); err != nil {
		t.Fatal(err)
	}
	if after := counts(); before != [2]int{3, 0} || added != [2]int{0, 3} || after != before {
		t.Errorf("config added and removed: %v %v %v", before, added, after)
	}
}

// maint --workspace picks packages without a config too, by folder or by name.
func TestSelectedDirectoriesByFolderAndName(t *testing.T) {
	files := map[string]string{"package.json": `{"workspaces":["packages/*"]}`}
	for _, name := range []string{"a", "b", "c"} {
		files["packages/"+name+"/package.json"] = `{"name":"` + name + `"}`
		files["packages/"+name+"/index.ts"] = quietSource
	}
	got, err := SelectedDirectories(monorepo(t, files), []string{"packages/a", "b"})
	if err != nil || !slices.Equal(got, []string{"packages/a", "packages/b"}) {
		t.Errorf("%q (%v)", got, err)
	}
}
