package engine_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const deepFlowBranches = 2500

// deepFlowSource is a generated-looking function with more branches in a row than the compiler follows for one
// reference, and then lines which refer to what was there before them.
func deepFlowSource(references string) string {
	var source strings.Builder
	source.WriteString("export function choose(entries: { ids: number[] }[], size: number, list?: number[]) {\n" +
		"  const fixed: number[] | undefined = list;\n  let current: number[] | undefined;\n")
	for branch := range deepFlowBranches {
		fmt.Fprintf(&source, "  if (size > %d) current = list;\n", branch)
	}
	source.WriteString(references + "}\n")
	return source.String()
}

// lookupSource has a finding that needs the type of a narrowed reference.
const lookupSource = `export async function pick(entries: { ids: number[] }[], resolve?: () => Promise<number[]>) {
  const merged = (await resolve?.()) ?? [];
  return entries.filter((entry) => entry.ids.some((id) => merged.includes(id)));
}
`

// shardedFindings lists "file:line rule" of every finding, in reply order.
func shardedFindings(t *testing.T, root string, names []string, checkers int) []string {
	t.Helper()
	var found []string
	for _, line := range scanShardedLines(t, root, names, checkers) {
		var reply struct {
			Outcome struct {
				Groups []struct {
					File     string `json:"file"`
					Findings []struct {
						RuleID string `json:"ruleId"`
						Line   int    `json:"line"`
					} `json:"findings"`
				} `json:"groups"`
			} `json:"outcome"`
		}
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		for _, group := range reply.Outcome.Groups {
			for _, finding := range group.Findings {
				found = append(found, fmt.Sprintf("%s:%d %s", filepath.Base(group.File), finding.Line, finding.RuleID))
			}
		}
	}
	return found
}

// A function too deep for flow analysis costs only its own types. It once left every later file of the same checker
// without types, so what a scan found depended on the number of shards, which follows the free memory.
func TestDeepFlowDoesNotChangeOtherFiles(t *testing.T) {
	want := []string{"before.ts:3 array-repeated-membership", "after.ts:3 array-repeated-membership"}
	for _, test := range []struct{ name, references string }{
		{"own reference", "  const merged = current ?? [];\n  return entries.filter((entry) => entry.ids.some((id) => merged.includes(id)));\n"},
		// The inner function has no branches, but what it captures is followed through those around it.
		{"captured reference", "  return entries.filter((entry) => entry.ids.some((id) => fixed?.includes(id)));\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			names := []string{"before.ts", "generated.ts", "after.ts"}
			sources := map[string]string{"before.ts": lookupSource, "generated.ts": deepFlowSource(test.references), "after.ts": lookupSource}
			for name, text := range sources {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, checkers := range []int{1, 2, 3} {
				if got := shardedFindings(t, root, names, checkers); !slices.Equal(got, want) {
					t.Errorf("%d checkers found %v, want %v", checkers, got, want)
				}
			}
		})
	}
}
