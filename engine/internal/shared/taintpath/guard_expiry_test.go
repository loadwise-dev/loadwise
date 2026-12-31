package taintpath_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript taint guard tests.
func TestParameterRewrittenBySiblingCallbackLosesItsGuard(t *testing.T) {
	for rewrite, guarded := range map[string]bool{"p = 'other';": false, "console.log(p);": true} {
		project := testprogram.New(t, map[string]string{"main.ts": `declare function sink(value: unknown): void;
function outer(p: string) {
  const rewrite = () => { ` + rewrite + ` };
  const consumer = () => { if (p === 'safe') { rewrite(); sink(p); } };
  consumer();
}`})
		use := testprogram.SinkArgument(t, project.File(t, "main.ts"), "sink")
		if got := ast.IsIdentifier(use) && taintpath.IsGuardedUse(use, use, project.Checker, false, ""); got != guarded {
			t.Errorf("%s: guarded %v", rewrite, got)
		}
	}
}

func TestCallbackGuardFollowsSetupWrites(t *testing.T) {
	for _, setup := range []string{"row = { label: 'ready' };", "Object.assign(row, { label: 'ready' });"} {
		project := testprogram.New(t, map[string]string{"main.ts": `declare function sink(value: string): void;
declare function earlier(value: string): void;
function outer(row: { label: string }) {
  const before = () => { if (row.label === 'ready') earlier(row.label); };
  ` + setup + `
  const consume = () => { if (row.label === 'ready') sink(row.label); };
  consume();
}`})
		source := project.File(t, "main.ts")
		for _, name := range []string{"sink", "earlier", "sink"} {
			use := testprogram.SinkArgument(t, source, name)
			if guarded := taintpath.IsGuardedUse(use, use, project.Checker, false, ""); guarded != (name == "sink") {
				t.Errorf("%s after %s: guarded %v", name, setup, guarded)
			}
		}
	}
}

func TestGuardExpiresOnlyWhenTheCheckedPathIsWrittenBeforeTheUse(t *testing.T) {
	for _, test := range []struct {
		statements string
		later      string
		rewritten  bool
	}{
		{"row.details.label = 'updated';", "", true},
		{"row.details = { label: 'updated', note: '' };", "", true},
		{"({ label: row.details.label } = { label: 'updated' });", "", true},
		{"const alias = row.details; [alias.label] = ['updated'];", "", true},
		{"row.details.note = 'updated';", "", false},
		{"({ label: row.details.note } = { label: 'updated' });", "", false},
		{"", "row.details.label = 'after the use';", false},
	} {
		project := testprogram.New(t, map[string]string{"main.ts": `declare function sink(value: string): void;
declare let row: { details: { label: string; note: string } };
const observation = row.details.label;
` + test.statements + `
sink(row.details.label);
` + test.later})
		sourceFile := project.File(t, "main.ts")
		read := testprogram.SinkArgument(t, sourceFile, "sink")
		observation := sourceFile.Statements.Nodes[2]
		if got := taintpath.IsPathRewrittenBetween(read, observation, read, project.Checker); got != test.rewritten {
			t.Errorf("%s%s: rewritten %v", test.statements, test.later, got)
		}
	}
}
