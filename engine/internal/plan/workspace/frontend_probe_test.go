package workspace

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Cases of test/accessibility/frontend-probe.test.ts.

// countingLister counts the listings of each folder.
type countingLister struct {
	Lister
	lists map[string]int
}

func (lister countingLister) List(request ListRequest) (Listing, error) {
	lister.lists[request.Dir]++
	return lister.Lister.List(request)
}

func initRepository(t *testing.T, root string) {
	t.Helper()
	command := exec.Command("git", "init", "-q")
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Skipf("git is unavailable: %v %s", err, output)
	}
}

func probeProject(t *testing.T, files map[string]string) (string, func(selectors ...string) bool) {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, files)
	return root, func(selectors ...string) bool {
		planner := newPlanner(root, Options{Lister: newSystemLister(root)})
		return planner.hasFrontendSourcesInWorkspaces(root, selectors)
	}
}

func TestFrontendProbeSeesChangesAndSkipsIgnoredAndGeneratedSources(t *testing.T) {
	root, probe := probeProject(t, map[string]string{
		"package.json":            `{}`,
		".gitignore":              "hidden/\n",
		"hidden/blocked.jsx":      "",
		"site/index.html":         "",
		"sub/coverage/index.html": "",
		"build/index.html":        "",
		"src/main.ts":             "",
	})
	initRepository(t, root)
	if probe() {
		t.Fatal("ignored and generated sources count")
	}
	template := filepath.Join(root, "src", "page.html.j2")
	writeFixture(t, root, map[string]string{"src/page.html.j2": "<img>"})
	if !probe() {
		t.Error("a new template is not seen")
	}
	if err := os.Remove(template); err != nil {
		t.Fatal(err)
	}
	if probe() {
		t.Error("a removed template still counts")
	}
	writeFixture(t, root, map[string]string{"package.json": `{"devDependencies":{"astro":"*"}}`})
	if !probe() {
		t.Error("a frontend dependency is not seen")
	}
	writeFixture(t, root, map[string]string{"package.json": `{}`})
	if probe() {
		t.Error("a removed dependency still counts")
	}
}

func TestFrontendProbeVisitsOnlySelectedPackages(t *testing.T) {
	_, probe := probeProject(t, map[string]string{
		"package.json":               `{"workspaces":["packages/*"]}`,
		"packages/app/package.json":  `{"name":"app"}`,
		"packages/app/src/app.astro": "",
		"packages/api/package.json":  `{"name":"api"}`,
		"packages/api/index.ts":      "",
		"packages/api/tsconfig.json": `{}`,
		"packages/app/tsconfig.json": `{}`,
	})
	if probe("api") || !probe("app") || !probe("unknown") {
		t.Error("selectors do not narrow the probe")
	}
}

func TestFrontendProbeFindsSelectedAngularInlineTemplates(t *testing.T) {
	const componentImport = `import { Component as View } from "@angular/core";`
	const inline = `@View({ template: '<img src="photo.jpg">' }) export class Card {}`
	for name, sample := range map[string]struct {
		file, source string
		want         bool
	}{
		"inline":              {"card.component.ts", componentImport + inline, true},
		"namespace":           {"card.component.ts", `import * as ng from "@angular/core"; @ng.Component({ "template": "<img>" }) class Card {}`, true},
		"external only":       {"card.component.ts", componentImport + `@View({ templateUrl: "./card.html" }) class Card {}`, false},
		"no template":         {"card.component.ts", componentImport + `@View({ selector: "card" }) class Card {}`, false},
		"unrelated decorator": {"card.component.ts", `import { View } from "./ui";` + inline, false},
		"different binding":   {"card.component.ts", `import { Component } from "@angular/core"; import { View } from "./ui";` + inline, false},
		"type only":           {"card.component.ts", `import type { Component as View } from "@angular/core";` + inline, false},
		"plain TypeScript":    {"card.ts", componentImport + inline, false},
	} {
		_, probe := probeProject(t, map[string]string{
			"package.json":                         `{"workspaces":["packages/*"],"dependencies":{"@angular/core":"*"}}`,
			"packages/ui/package.json":             `{"name":"ui"}`,
			"packages/ui/tsconfig.json":            `{}`,
			"packages/ui/src/cards/" + sample.file: sample.source,
		})
		if got := probe("ui"); got != sample.want {
			t.Errorf("%s: frontend = %v, want %v", name, got, sample.want)
		}
	}
}

func TestFrontendListingIsReadOnceAndUnreadableFoldersCount(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"package.json": `{}`, "index.ts": "export {};"})
	lister := countingLister{newSystemLister(root), map[string]int{}}
	planner := newPlanner(root, Options{Lister: lister})
	if planner.hasFrontendSources(root) || planner.mayHavePerfMarkup(root) || lister.lists[root] != 1 {
		t.Errorf("%d listings", lister.lists[root])
	}
	blocked := newPlanner(root, Options{Lister: skippingLister{newSystemLister(root), filepath.Join(root, "blocked")}})
	if !blocked.hasFrontendSources(root) || !blocked.mayHavePerfMarkup(root) {
		t.Error("a folder that cannot be read may hold markup")
	}
}

func TestConfiglessPerformanceRequiresEligibleMarkup(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"public/vendor/docs/index.html": "",
		"src/main.js":                   "export const value = 1;",
	})
	discover := func(isScanned func(string) bool) *Target {
		t.Helper()
		target, err := Discover(root, Options{
			Checkers: []string{"perf", "rel"}, Lister: newSystemLister(root), IsScanned: isScanned,
		})
		if err != nil {
			t.Fatal(err)
		}
		if target.SourceError != "" {
			t.Fatal(target.SourceError)
		}
		return target
	}
	if target := discover(nil); len(target.Children) != 0 {
		t.Errorf("vendored HTML scheduled a checker without inputs: %v", target.Children)
	}

	writeFixture(t, root, map[string]string{"public/index.html": ""})
	index := filepath.Join(root, "public", "index.html")
	if target := discover(func(file string) bool { return file != index }); len(target.Children) != 0 {
		t.Errorf("ignored HTML scheduled a checker without inputs: %v", target.Children)
	}
	source := discover(nil).Source
	if source == nil || source.Markup == nil || len(source.Markup.Files) != 1 || source.Markup.Files[0] != filepath.ToSlash(index) {
		t.Error("expected the project index.html to be checked on its own")
	}
}

func TestAccessibilityReadsFrontendOutsideConfiguredProjects(t *testing.T) {
	const page = "export const Page = () => <img src=\"map.png\" />;\n"
	for name, sample := range map[string]struct {
		files map[string]string
		skips bool
	}{
		"page beside a configured server": {map[string]string{"web/page.jsx": page}, false},
		"page in the configured server":   {map[string]string{"server/page.jsx": page}, false},
		"no page at all":                  {nil, true},
	} {
		files := map[string]string{"package.json": `{}`, "server/jsconfig.json": `{}`, "server/main.js": "exports.start = 1;\n", "web/index.html": "<html></html>"}
		maps.Copy(files, sample.files)
		root := monorepo(t, files)
		target, err := Discover(root, Options{Project: ".", Checkers: []string{"a11y"}, Lister: newSystemLister(root)})
		if err != nil || target.SourceError != "" || target.Source == nil {
			t.Fatalf("%s: error %v, target %+v", name, err, target)
		}
		if target.Source.SkipProgram != sample.skips {
			t.Errorf("%s: skips the source scan = %v, want %v", name, target.Source.SkipProgram, sample.skips)
		}
	}
}
