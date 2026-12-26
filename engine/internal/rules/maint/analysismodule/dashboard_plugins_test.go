package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDashboardPluginEntries(t *testing.T) {
	for _, sample := range []struct {
		name, manifest string
		want           []string
	}{
		{"both parts", `{"id":"alerts","server":true,"ui":true}`, []string{"server/index", "public/index"}},
		{"browser only", `{"id":"alerts","server":false,"ui":true}`, []string{"public/index"}},
		{"nested", `{"type":"plugin","id":"@org/alerts","plugin":{"id":"alerts","server":true,"browser":true}}`, []string{"server/index", "public/index"}},
		{"no plugin", `{"server":true}`, nil},
		{"address of a server", `{"id":"alerts","server":"localhost"}`, nil},
	} {
		files := vfstest.FromMap(map[string]string{"/p/kibana.json": sample.manifest}, true)
		if got := dashboardPluginEntries(readConfig(files, "/p", "kibana.json")); !slices.Equal(got, sample.want) {
			t.Errorf("%s: got %v, want %v", sample.name, got, sample.want)
		}
	}
}

func TestDocusaurusThemeFilesAreLoadedByPath(t *testing.T) {
	frameworks := conventionFrameworks([]string{"@docusaurus/core", "react"})
	for file, want := range map[string]bool{
		"src/theme/Root.js":                    true,
		"src/theme/DocItem/index.tsx":          true,
		"src/theme/prism-include-languages.js": true,
		"src/theme/Navbar/helpers.ts":          false,
		"src/theme/utils/index.ts":             false,
		"src/components/theme/Button.js":       false,
	} {
		if got := isFrameworkConventionFile(frameworks, file); got != want {
			t.Errorf("%s: got %v, want %v", file, got, want)
		}
	}
	if isFrameworkConventionFile(conventionFrameworks([]string{"react"}), "src/theme/Root.js") {
		t.Error("a package without Docusaurus has no theme convention")
	}
}

func TestDashboardManifestNamesTheEntriesBesideIt(t *testing.T) {
	const server = "plugins/alerts/server/index.ts"
	for value, want := range map[string]bool{"true": true, "false": false} {
		manifest := "{\n  // Read by the host.\n  \"type\": \"plugin\", \"plugin\": {\"id\": \"alerts\", \"server\": " + value + "}\n}"
		fileSystem := vfstest.FromMap(map[string]string{
			"/p/package.json": `{"name":"p"}`, "/p/plugins/alerts/kibana.jsonc": manifest, "/p/" + server: "export const plugin = 1",
		}, true)
		entryPoints := createEntryPoints(entryPointInput{
			fileSystem: fileSystem, root: "/p", inventory: []string{"package.json", "plugins/alerts/kibana.jsonc", server}, sourceFiles: []string{server},
		})
		if got := entryPoints.IsEntryPoint(server); got != want {
			t.Errorf("server %s: IsEntryPoint = %v, want %v", value, got, want)
		}
	}
}
