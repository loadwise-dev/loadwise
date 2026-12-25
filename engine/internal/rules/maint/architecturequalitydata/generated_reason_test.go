package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestGeneratedReasonNamesTheEvidence(t *testing.T) {
	known := ProjectSources{
		Archived:  jskit.NewSet[string](),
		Generated: jskit.NewSet("api/client.ts", "generated/client.ts", "public/app.js", "public/app.min.js"),
		Notices:   jskit.NewSet("api/client.ts"),
	}
	for file, want := range map[string]string{
		"api/client.ts": GeneratedSourceReason, "generated/client.ts": generatedPathReason,
		"public/app.js": bundledSourceReason, "public/app.min.js": bundledSourceReason,
	} {
		if got, _ := SourceContext(known, rule.NewFinding(file, 1, 1, "deep-control-flow", "")); got != want {
			t.Errorf("%s: got %q", file, got)
		}
	}
}
