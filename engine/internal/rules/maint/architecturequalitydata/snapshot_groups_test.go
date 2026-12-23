package architecturequalitydata

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func knownReason(known ProjectSources, file, ruleID string, related ...string) (string, bool) {
	finding := rule.NewFinding(file, 1, 1, ruleID, "message")
	if len(related) > 0 {
		sites := []any{}
		for _, site := range related {
			sites = append(sites, rule.NewObject().Set("file", site))
		}
		finding.Set("related", sites)
	}
	return SourceContext(known, finding)
}

func TestPinnedForkUnusedExport(t *testing.T) {
	const file = "src/third_party/example-widget/dom/main.ts"
	const notice = "/** @license\n * Licensed to the Example Software Foundation under one or more contributor license agreements.\n */\n"
	const source = "export function match() {}"
	const pin = "Forked from:\nhttps://github.com/example/incubator-widget/tree/0123456789abcdef0123456789abcdef01234567\n"
	for _, sample := range []struct {
		origin, header string
		want           bool
	}{
		{pin, notice, true},
		{pin, "", false},
		{pin, strings.Replace(notice, "Example", "Other", 1), false},
		{strings.Replace(pin, "widget", "other", 1), notice, false},
		{strings.Replace(pin, "Forked from:", "Docs:", 1), notice, false},
		{"", notice, false},
	} {
		files := vfstest.FromMap(map[string]string{
			"/p/" + file:                           sample.header + source,
			"/p/src/third_party/example-widget.md": sample.origin,
		}, true)
		known := ProjectSources{Root: "/p", Files: files}
		if _, got := knownReason(known, file, "unused-export"); got != sample.want {
			t.Errorf("%+v: got contextual=%t", sample, got)
		}
	}
}

func TestPluginUpdateOwnsOnlyItsGeneratedAPITypes(t *testing.T) {
	const update = `{"scripts":{"update":"npm install -g generator-joplin && yo joplin --update"}}`
	for _, example := range []struct {
		name, manifest, file  string
		hasDeclarations, want bool
	}{
		{"generated", update, "api/types.ts", true, true},
		{"authored", update, "src/api/types.ts", true, false},
		{"custom", update, "api/custom.ts", true, false},
		{"missing declarations", update, "api/types.ts", false, false},
		{"no update", `{"scripts":{"update":"echo yo joplin --update"}}`, "api/types.ts", true, false},
		{"broken manifest", `{"scripts":`, "api/types.ts", true, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := map[string]string{"/p/plugin/package.json": example.manifest, "/p/plugin/src/manifest.json": "{}"}
			if example.hasDeclarations {
				files["/p/plugin/api/Joplin.d.ts"] = "export default class Joplin {}"
			}
			known := ProjectSources{Root: "/p", Files: vfstest.FromMap(files, true)}
			if _, found := knownReason(known, "plugin/"+example.file, "explicit-any"); found != example.want {
				t.Errorf("contextual = %v, want %v", found, example.want)
			}
		})
	}
}

func TestDuplicatesStayContextualOnlyBesideFewerThanTwoLiveCopies(t *testing.T) {
	archive := "handoffs/release/before/src/accounts.ts"
	live := "backend/src/accounts.ts"
	ordinary := "features/before/src/accounts.ts"
	archived := ArchivedCopies([]string{archive, live, "snapshots/release/after/src/missing.ts", ordinary})
	if got := strings.Join(archived.Values(), ","); got != archive {
		t.Fatalf("archived copies = %s", got)
	}
	known := ProjectSources{Archived: archived, Generated: jskit.NewSet[string]()}
	if _, found := knownReason(known, archive, "duplicate-implementation", live); !found {
		t.Error("an archived copy of one live file is knownual")
	}
	if reason, found := knownReason(known, archive, "duplicate-implementation", live, ordinary); found {
		t.Errorf("an archive hid a live pair: %s", reason)
	}
	known.Generated = jskit.NewSet(archive)
	if reason, found := knownReason(known, archive, "query-mutates-state"); found {
		t.Errorf("a generated archive excuses a mutating query: %q", reason)
	}

	known = ProjectSources{Archived: jskit.NewSet[string](), Generated: jskit.NewSet[string](), Bundles: jskit.NewSet("assets/widget.js")}
	if reason, _ := knownReason(known, "src/first.js", "duplicate-implementation", "assets/widget.js"); !strings.Contains(reason, "bundles") {
		t.Errorf("one authored copy beside a bundle: %q", reason)
	}
	if reason, found := knownReason(known, "src/first.js", "duplicate-implementation", "assets/widget.js", "src/second.js"); found {
		t.Errorf("two authored copies: %q", reason)
	}
}

func TestTestSeedAndScriptSourcesAreContextualForFunctionRules(t *testing.T) {
	known := ProjectSources{Archived: jskit.NewSet[string](), Generated: jskit.NewSet[string]()}
	for _, file := range []string{"test/helper.cjs", "src/users.spec.ts", "prisma/seed.ts", "seeds/bootstrap.ts", "scripts/run.ts", "db/users.seed.ts"} {
		for _, ruleID := range []string{"high-branch-complexity", "query-mutates-state"} {
			if _, found := knownReason(known, file, ruleID); !found {
				t.Errorf("%s %s is not knownual", file, ruleID)
			}
		}
		if reason, found := knownReason(known, file, "dependency-cycle"); found {
			t.Errorf("%s dependency-cycle: %q", file, reason)
		}
	}
	if reason, found := knownReason(known, "src/users.service.ts", "deep-control-flow"); found {
		t.Errorf("a service is knownual: %q", reason)
	}
}

func TestVendoredFlowContextNeedsLocalAttributionOrAMinifiedName(t *testing.T) {
	const attribution = "# MIT License\n\nCopyright (c) 2026 Pixel Point\n"
	knownual := []string{"public/assets/library.min.js"}
	files := map[string]string{
		"/p/LICENSE.txt":                               attribution,
		"/p/src/vendors/LICENSE.txt":                   attribution,
		"/p/src/vendors/PublishedAdapter/package.json": `{"name":"owned-adapter"}`,
		"/p/src/vendors/PublishedAdapter/LICENSE.txt":  attribution,
		"/p/src/vendors/Unknown/NOTICE.txt":            "This package includes both internal and external software.",
		"/p/src/vendors/Oversized/NOTICE.txt":          attribution + strings.Repeat(" ", 8*1024),
		"/p/src/vendor-adapter/LICENSE.txt":            attribution,
	}
	for _, folder := range []string{"vendor", "vendors", "third-party", "third_party"} {
		files["/p/src/"+folder+"/interactive-dither/LICENSE.txt"] = attribution
		knownual = append(knownual, "src/"+folder+"/interactive-dither/effect.js")
	}
	known := ProjectSources{Files: vfstest.FromMap(files, true), Root: "/p", Archived: jskit.NewSet[string](), Generated: jskit.NewSet[string]()}
	maintained := []string{
		"src/vendors/GoogleGemini/actions/text/message.operation.ts", "src/vendor/owned-adapter/effect.js",
		"src/vendors/collection-entry.ts", "src/vendors/PublishedAdapter/index.ts", "src/vendors/Unknown/index.ts",
		"src/vendors/Oversized/index.ts", "src/vendor-adapter/effect.js",
	}
	for _, ruleID := range []string{"high-branch-complexity", "deep-control-flow"} {
		for _, file := range knownual {
			if reason, _ := knownReason(known, file, ruleID); !strings.Contains(reason, "vendored") {
				t.Errorf("%s %s: reason %q", file, ruleID, reason)
			}
		}
		for _, file := range maintained {
			if reason, found := knownReason(known, file, ruleID); found {
				t.Errorf("%s %s: reason %q", file, ruleID, reason)
			}
		}
	}
	for _, ruleID := range []string{"duplicate-implementation", "query-mutates-state", "folder-boundary"} {
		for _, file := range knownual {
			if reason, found := knownReason(known, file, ruleID); found {
				t.Errorf("%s %s: reason %q", file, ruleID, reason)
			}
		}
	}
}
