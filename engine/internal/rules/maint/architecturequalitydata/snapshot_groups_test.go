package architecturequalitydata

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// sources is what SourceContext knows about the project besides the finding.
type sources struct {
	files                        vfs.FS
	root                         string
	archived, generated, bundles *jskit.Set[string]
}

func knownReason(known sources, file, ruleID string, related ...string) (string, bool) {
	finding := rule.NewFinding(file, 1, 1, ruleID, "message")
	if len(related) > 0 {
		sites := []any{}
		for _, site := range related {
			sites = append(sites, rule.NewObject().Set("file", site))
		}
		finding.Set("related", sites)
	}
	return SourceContext(known.files, finding, known.archived, known.generated, known.root, known.bundles)
}

func TestDuplicatesStayContextualOnlyBesideFewerThanTwoLiveCopies(t *testing.T) {
	archive := "handoffs/release/before/src/accounts.ts"
	live := "backend/src/accounts.ts"
	ordinary := "features/before/src/accounts.ts"
	archived := ArchivedCopies([]string{archive, live, "snapshots/release/after/src/missing.ts", ordinary})
	if got := strings.Join(archived.Values(), ","); got != archive {
		t.Fatalf("archived copies = %s", got)
	}
	known := sources{archived: archived, generated: jskit.NewSet[string]()}
	if _, found := knownReason(known, archive, "duplicate-implementation", live); !found {
		t.Error("an archived copy of one live file is knownual")
	}
	if reason, found := knownReason(known, archive, "duplicate-implementation", live, ordinary); found {
		t.Errorf("an archive hid a live pair: %s", reason)
	}
	known.generated = jskit.NewSet(archive)
	if reason, found := knownReason(known, archive, "query-mutates-state"); found {
		t.Errorf("a generated archive excuses a mutating query: %q", reason)
	}

	known = sources{archived: jskit.NewSet[string](), generated: jskit.NewSet[string](), bundles: jskit.NewSet("assets/widget.js")}
	if reason, _ := knownReason(known, "src/first.js", "duplicate-implementation", "assets/widget.js"); !strings.Contains(reason, "bundles") {
		t.Errorf("one authored copy beside a bundle: %q", reason)
	}
	if reason, found := knownReason(known, "src/first.js", "duplicate-implementation", "assets/widget.js", "src/second.js"); found {
		t.Errorf("two authored copies: %q", reason)
	}
}

func TestTestSeedAndScriptSourcesAreContextualForFunctionRules(t *testing.T) {
	known := sources{archived: jskit.NewSet[string](), generated: jskit.NewSet[string]()}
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
	known := sources{files: vfstest.FromMap(files, true), root: "/p", archived: jskit.NewSet[string](), generated: jskit.NewSet[string]()}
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
