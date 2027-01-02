package fix

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

// One repeated line shares its enclosing declaration. The other spans two functions.
// A full scan reserves an occurrence suffix for the first pair and scopes the second by name.
func TestDefaultTimeoutIDsSelectTheSameCallInFullScans(t *testing.T) {
	const source = `import "node:fs";
export async function refresh(target: string, custom: boolean) {
  if (custom) {
    await fetch(target);
  } else {
    const target = "https://api.example.org/default";
    await fetch(target);
  }
}
export async function customSync(resource: string) {
  await fetch(resource);
}
export async function nightlySync() {
  const resource = "https://api.example.org/nightly";
  await fetch(resource);
  await fetch("https://api.example.org/status");
}
`
	t.Setenv("LOADWISE_INTERNAL_RUN_HIDDEN_RULES", "")
	t.Setenv("LOADWISE_SHOW_UNPROVEN_RULES", "")
	t.Setenv(safeOnlyVariable, "")
	root := project(t, map[string]string{
		"package.json":   `{"name":"app","private":true}`,
		"src/refresh.ts": source,
	})
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	type site struct {
		ID, RuleID, ContextualReason string
		Line                         int
		Fix                          struct{ Changes []struct{ Line int } }
	}
	check := func(extra ...string) map[int]site {
		t.Helper()
		args := append([]string{"check", "--json", "--only", "rel"}, extra...)
		result, err := checkrun.Run(checkrun.Options{Cwd: root, Argv: args, Getenv: os.Getenv, PackageRoot: packageRoot})
		if err != nil {
			t.Fatal(err)
		}
		var report struct{ Reliability struct{ Findings []site } }
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v: %v (%s)", args, err, result.Stderr)
		}
		found := map[int]site{}
		for _, finding := range report.Reliability.Findings {
			if finding.RuleID == "http-call-without-timeout" {
				found[finding.Line] = finding
			}
		}
		return found
	}
	visible, full := check(), check("--all-findings")
	if len(visible) != 3 || len(full) != 5 || full[4].ContextualReason == "" || full[11].ContextualReason == "" ||
		len(full[4].Fix.Changes) == 0 || len(full[11].Fix.Changes) == 0 {
		t.Fatalf("expected three default and two contextual timeout findings, got %d default, %d full", len(visible), len(full))
	}
	for _, line := range []int{7, 15, 16} {
		id := visible[line].ID
		if id == "" || full[line].ID != id {
			t.Errorf("line %d: default id %q, full id %q", line, id, full[line].ID)
		}
		var stdout, stderr bytes.Buffer
		session := &Session{Cwd: root, PackageRoot: packageRoot, Stdout: &stdout, Stderr: &stderr}
		_, err := Run(session, []string{"--only", "rel", "--id", id, "--dry-run", "--json", "--no-comments", "--no-format", "--no-verify-types"})
		if err != nil {
			t.Errorf("line %d: %v (%s)", line, err, stderr.String())
			continue
		}
		var preview struct{ Applied []site }
		if err := json.Unmarshal(stdout.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if len(preview.Applied) != 1 || preview.Applied[0].ID != id || preview.Applied[0].Line != line || preview.Applied[0].ContextualReason != "" {
			t.Errorf("default id %s should select only line %d, got %+v", id, line, preview.Applied)
		} else if edits := preview.Applied[0].Fix.Changes; len(edits) != 1 || edits[0].Line != line {
			t.Errorf("default id %s should edit only line %d, got %+v", id, line, edits)
		}
	}
}
