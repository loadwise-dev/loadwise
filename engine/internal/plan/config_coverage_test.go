package plan

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestExplicitPerformanceConfigDoesNotWiden(t *testing.T) {
	run := sourceRun{source: &workspace.Source{Entries: []workspace.ScanEntry{{Config: "tsconfig.json", Explicit: true}}}}
	run.outsideProjects(func(string) []string {
		t.Fatal("explicit project must not sweep additional TypeScript sources")
		return nil
	}, nil, run.projectLookup())
}

func checkPerformanceInputs(t *testing.T, files, want map[string]string, args ...string) Child {
	t.Helper()
	got := map[string]string{}
	child := performanceConfigPlan(t, files, func(request *protocol.Request) ([]*protocol.Reply, error) {
		var replies []*protocol.Reply
		for _, job := range request.Jobs {
			for _, file := range job.Inputs {
				input := filepath.Base(file)
				if _, ok := got[input]; ok {
					t.Errorf("duplicate input %s", input)
				}
				config := ""
				if job.Config != "" {
					folder, _ := filepath.Rel(request.CurrentDirectory, filepath.Dir(job.Config))
					config = filepath.ToSlash(folder)
				}
				got[input] = config
			}
			replies = append(replies, &protocol.Reply{Kind: "outcome", Outcome: &protocol.Outcome{Index: job.Index, Scanned: job.Inputs}})
		}
		return replies, nil
	}, args...)
	if child.Err != nil || child.Source == nil {
		t.Fatalf("expected performance coverage, got %v with inputs %v", child.Err, got)
	}
	if child.Source.Failure != nil {
		t.Fatal(child.Source.Failure)
	}
	if child.Source.ScannedFiles != len(want) {
		t.Errorf("scanned %d files, want %d", child.Source.ScannedFiles, len(want))
	}
	if !maps.Equal(got, want) {
		t.Errorf("programs = %v, want %v", got, want)
	}
	return child
}

func TestPerformanceOutsideConfigInclude(t *testing.T) {
	checkPerformanceInputs(t, map[string]string{
		"tsconfig.json":             `{"extends":"./base","include":["src"]}`,
		"base.json":                 `{"exclude":["private"]}`,
		"src/main.ts":               "",
		"server/index.ts":           "",
		"functions/tsconfig.json":   `{"include":["src"],"exclude":["src/unwanted.ts"]}`,
		"functions/src/app.ts":      "",
		"functions/src/unwanted.ts": "",
		"private/excluded.ts":       "",
		"server/types.d.ts":         "",
		"loadwise.config.json":      `{"ignore":["server/ignored.ts"]}`,
		"server/ignored.ts":         "",
	}, map[string]string{"main.ts": ".", "index.ts": "", "app.ts": "functions"})
}

func TestPerformanceEmptyIncludeFallback(t *testing.T) {
	notes := checkPerformanceInputs(t, map[string]string{
		"tsconfig.json": `{"include":["source"]}`,
		"src/main.ts":   "",
	}, map[string]string{"main.ts": ""}).Notes
	if !strings.Contains(strings.Join(notes, "\n"), "No inputs were found") {
		t.Errorf("expected TS18003 note, got %v", notes)
	}
}

func TestPerformanceEmptyIncludeWithIgnoredMarkup(t *testing.T) {
	files := map[string]string{
		"tsconfig.json":        `{"compilerOptions":{"allowJs":true},"include":["src/**/*"]}`,
		"loadwise.config.json": `{"ignore":["Page.vue","src/generated.ts"]}`,
		"Page.vue":             `<template><div v-for="row in rows"></div></template>`,
	}
	child := performanceConfigPlan(t, files, func(*protocol.Request) ([]*protocol.Reply, error) {
		t.Error("ignored markup should not reach the engine")
		return nil, nil
	})
	if child.Source == nil || child.Source.Failure == nil || child.Source.Failure.Internal ||
		!strings.Contains(strings.Join(child.Notes, "\n"), "No inputs were found") {
		t.Fatalf("expected a config error after an empty fallback, got %v and %v", child.Err, child.Notes)
	}
	files["outside.ts"] = ""
	checkPerformanceInputs(t, files, map[string]string{"outside.ts": ""})
	// A valid include entirely filtered out by policy remains an empty selection.
	delete(files, "outside.ts")
	files["src/generated.ts"] = ""
	checkPerformanceInputs(t, files, map[string]string{})
}

func TestPerformanceFallbackJavaScript(t *testing.T) {
	t.Run("restricted include with allowJs", func(t *testing.T) {
		checkPerformanceInputs(t, map[string]string{
			"tsconfig.json":              `{"compilerOptions":{"allowJs":true},"include":["src"],"exclude":["private"]}`,
			"src/main.ts":                "",
			"server/extra.ts":            "",
			"server/helper.js":           "",
			"server/webpack.config.js":   "",
			"server/.prettierrc.cjs":     "",
			"server/generated/client.js": "",
			"server/vendor/bundle.js":    "",
			"server/report.min.js":       "",
			"private/excluded.js":        "",
		}, map[string]string{"main.ts": ".", "extra.ts": "", "helper.js": ""})
	})
	t.Run("companion leaves part of the directory uncovered", func(t *testing.T) {
		checkPerformanceInputs(t, map[string]string{
			"tsconfig.json":      `{"include":["src"]}`,
			"jsconfig.json":      `{"compilerOptions":{"allowJs":true},"include":["scripts"],"exclude":["private"]}`,
			"src/main.ts":        "",
			"scripts/worker.js":  "",
			"private/ignored.js": "",
			"other/helper.js":    "",
		}, map[string]string{"main.ts": ".", "worker.js": ".", "helper.js": ""})
	})
	t.Run("nested project owns JS and applies exclusions", func(t *testing.T) {
		checkPerformanceInputs(t, map[string]string{
			"tsconfig.json":         `{"include":["src"]}`,
			"src/main.ts":           "",
			"server/tsconfig.json":  `{"compilerOptions":{"allowJs":true},"include":["src"],"exclude":["private"]}`,
			"server/src/api.ts":     "",
			"server/src/helper.js":  "",
			"server/private/old.js": "",
			"server/private/old.ts": "",
			"loadwise.config.json":  `{"ignore":["server/src/ignored.js"]}`,
			"server/src/ignored.js": "",
		}, map[string]string{"main.ts": ".", "api.ts": "server", "helper.js": "server"})
	})
	t.Run("empty include with allowJs", func(t *testing.T) {
		notes := checkPerformanceInputs(t, map[string]string{
			"tsconfig.json": `{"compilerOptions":{"allowJs":true},"include":["missing"]}`,
			"server/api.ts": "",
		}, map[string]string{"api.ts": ""}).Notes
		if !strings.Contains(strings.Join(notes, "\n"), "No inputs were found") {
			t.Errorf("expected TS18003 note, got %v", notes)
		}
	})
}

func TestPerformancePartialProjectReferences(t *testing.T) {
	files := map[string]string{
		"package.json":             `{"workspaces":["packages/*"]}`,
		"packages/a/package.json":  `{"name":"a"}`,
		"packages/a/tsconfig.json": `{}`,
		"packages/a/src/a.ts":      "",
		"packages/b/package.json":  `{"name":"b"}`,
		"packages/b/tsconfig.json": `{}`,
		"packages/b/b.ts":          "",
	}
	want := map[string]string{"a.ts": "packages/a", "b.ts": "packages/b"}
	files["tsconfig.json"] = `{"files":[],"references":[{"path":"packages/a"}]}`
	checkPerformanceInputs(t, files, want)
	checkPerformanceInputs(t, files, map[string]string{"a.ts": "packages/a"}, "--workspace", "a")
	delete(files, "tsconfig.json")
	files["scripts/build.ts"] = ""
	files["tools/task.mjs"] = ""
	want["build.ts"] = ""
	want["task.mjs"] = ""
	checkPerformanceInputs(t, files, want)
}

func TestWorkspaceFallbackDistinguishesJSXFromDeclarations(t *testing.T) {
	files := map[string]string{
		"pnpm-workspace.yaml":                    "packages:\n- 'packages/*'\n",
		"packages/ui/package.json":               `{"name":"ui"}`,
		"packages/ui/tsconfig.json":              `{"compilerOptions":{"allowJs":true},"include":["src"],"exclude":["generated-icons"]}`,
		"packages/ui/src/main.ts":                "",
		"packages/ui/tools/Card.d.tsx":           "export const Card = () => <div/>",
		"packages/ui/tools/Label.d.jsx":          "export const Label = () => <label/>",
		"packages/ui/tools/types.d.ts":           "",
		"packages/ui/tools/types.d.mts":          "",
		"packages/ui/tools/types.d.cts":          "",
		"packages/ui/generated-icons/Icon.d.tsx": "",
		"packages/ui/private/package.json":       `{"name":"private"}`,
		"packages/ui/private/Hidden.d.jsx":       "",
	}
	want := map[string]string{"main.ts": "packages/ui", "Card.d.tsx": "", "Label.d.jsx": ""}
	checkPerformanceInputs(t, files, want, "--workspace", "ui")
	files["tsconfig.json"] = `{"files":[],"references":[{"path":"packages/ui"}]}`
	checkPerformanceInputs(t, files, want)
}

func TestWorkspaceFallbackRespectsMembership(t *testing.T) {
	files := map[string]string{
		"pnpm-workspace.yaml":                   "packages:\n- 'packages/*'\n- '!packages/skip*'\n- 'packages/skip-then-keep'\n- '!tools/fixtures'\n",
		"packages/api/package.json":             `{"name":"api"}`,
		"packages/api/tsconfig.json":            `{"include":["src"]}`,
		"packages/api/src/api.ts":               "",
		"packages/api/tools/build.ts":           "",
		"packages/api/private/package.json":     `{"private":true}`,
		"packages/api/private/hidden.ts":        "",
		"packages/api/private/hidden.js":        "",
		"packages/skip/package.json":            `{"name":"skip"}`,
		"packages/skip/tsconfig.json":           "{}",
		"packages/skip/unwanted.ts":             "",
		"packages/skip/unwanted.js":             "",
		"packages/skip-then-keep/package.json":  `{"name":"kept"}`,
		"packages/skip-then-keep/tsconfig.json": "{}",
		"packages/skip-then-keep/kept.ts":       "",
		"tools/fixtures/sample.ts":              "",
		"tools/task.ts":                         "",
		"tools/build.js":                        "",
		"unrelated/package.json":                `{"private":true}`,
		"unrelated/tsconfig.json":               "{}",
		"unrelated/extra.ts":                    "",
		"unrelated/extra.js":                    "",
	}
	want := map[string]string{"api.ts": "packages/api", "build.ts": "", "kept.ts": "packages/skip-then-keep", "task.ts": "", "build.js": ""}
	checkPerformanceInputs(t, files, want)
	checkPerformanceInputs(t, files, map[string]string{"api.ts": "packages/api", "build.ts": ""}, "--workspace", "api")
	files["tsconfig.json"] = `{"files":["main.ts"],"references":[{"path":"packages/api"}]}`
	files["main.ts"] = ""
	want["main.ts"] = "."
	checkPerformanceInputs(t, files, want)
}

func TestPerformanceOutsideConfigScope(t *testing.T) {
	checkPerformanceInputs(t, map[string]string{
		"tsconfig.json":          `{"include":["app/src"],"exclude":["app/private"]}`,
		"app/src/main.ts":        "",
		"app/server/index.ts":    "",
		"app/private/skipped.ts": "",
		"outside.ts":             "",
	}, map[string]string{"main.ts": ".", "index.ts": ""}, "app")
}

func TestPerformanceReferenceExcludesStillApply(t *testing.T) {
	checkPerformanceInputs(t, map[string]string{
		"tsconfig.json":     `{"files":[],"references":[{"path":"tsconfig.app.json"}]}`,
		"tsconfig.app.json": `{"include":["app"],"exclude":["ignored"]}`,
		"app/main.ts":       "",
		"ignored/hidden.ts": "",
		"server/index.ts":   "",
	}, map[string]string{"main.ts": ".", "index.ts": ""})
}

func TestPerformanceBrokenNestedProject(t *testing.T) {
	child := checkPerformanceInputs(t, map[string]string{
		"tsconfig.json":         `{"include":["src"],"exclude":["private"]}`,
		"src/main.ts":           "",
		"server/tsconfig.json":  `{"exclude":`,
		"server/index.ts":       "",
		"private/tsconfig.json": `{"exclude":`,
		"private/ignored.ts":    "",
	}, map[string]string{"main.ts": "."})
	if skipped := child.Source.SkippedFiles; len(skipped) != 1 || filepath.Base(skipped[0].File) != "index.ts" {
		t.Errorf("expected one skipped file, got %v", skipped)
	}
}

func TestPerformanceNestedProjectLimitReportsOmittedFolders(t *testing.T) {
	const discoveryLimit = 32
	files := map[string]string{}
	want := map[string]string{}
	for index := range discoveryLimit + 2 {
		folder := fmt.Sprintf("project%02d", index)
		files[folder+"/tsconfig.json"] = "{}"
		files[folder+"/"+folder+".ts"] = "export const value = 1"
		if index < discoveryLimit {
			want[folder+".ts"] = folder
		}
	}
	child := checkPerformanceInputs(t, files, want)
	skipped := child.Source.SkippedFiles
	if len(skipped) != 2 || skipped[0].File != "project32" || skipped[1].File != "project33" ||
		!strings.Contains(skipped[0].Reason, "discovery limit") {
		t.Errorf("missing capped projects: %v", skipped)
	}
	selected := checkPerformanceInputs(t, files, map[string]string{"project32.ts": "project32"}, "project32")
	if skipped := selected.Source.SkippedFiles; len(skipped) != 0 {
		t.Errorf("selecting a project should avoid the limit: %v", skipped)
	}
}
