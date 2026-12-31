package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestSecurityReportsKeepIncompleteDependencyCoverage(t *testing.T) {
	directory := t.TempDir()
	env := testEnv(directory)
	render := func(format string, skippedIdentities float64) Outcome {
		coverage := jsv.NewObject(
			jsv.Member{Key: "lockfile", Value: "package-lock.json"},
			jsv.Member{Key: "manager", Value: "npm"},
			jsv.Member{Key: "skippedIdentities", Value: skippedIdentities},
		)
		return env.FinishSecurity(SourceRun{
			Pillar: "security",
			Result: jsv.NewObject(
				jsv.Member{Key: "scannedFiles", Value: float64(0)},
				jsv.Member{Key: "scannedPackages", Value: float64(0)},
				jsv.Member{Key: "findings", Value: []any{}},
				jsv.Member{Key: "dependencyCoverage", Value: coverage},
			),
			Project:    directory,
			HasProject: true,
			Output:     text.SourceOptions{Format: format, Pillar: "security", Root: directory, Render: renderer(directory)},
		})
	}
	const reason = "none of the package identities in package-lock.json could be checked"
	sarif := render("sarif", 2)
	if sarif.Code != 2 {
		t.Errorf("code %d", sarif.Code)
	}
	for _, part := range []string{`"executionSuccessful": false`, "toolExecutionNotifications", reason} {
		if !strings.Contains(sarif.Stdout, part) {
			t.Errorf("sarif lacks %q:\n%s", part, sarif.Stdout)
		}
	}
	if warning := render("github", 2); !strings.HasPrefix(warning.Stdout, "::warning ") || !strings.Contains(warning.Stdout, reason) {
		t.Errorf("github: %q", warning.Stdout)
	}
	if complete := render("github", 0); complete.Code != 0 || complete.Stdout != "" {
		t.Errorf("complete: %d %q", complete.Code, complete.Stdout)
	}
}
