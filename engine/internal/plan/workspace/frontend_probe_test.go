package workspace

import (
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
