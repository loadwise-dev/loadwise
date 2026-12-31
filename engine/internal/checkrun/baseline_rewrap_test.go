package checkrun

// The baseline cases of test/shared/agent/agent-verdicts.test.ts: the context fingerprint that still finds a recorded
// statement after it was rewrapped.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const (
	fetchSource = "export function load(ids: string[]) {\n  const rows = fetchAll(ids, { limit: 10 });\n  return rows;\n}\n"
	fetchRewrap = "export function load(ids: string[]) {\n  const rows = fetchAll(\n    ids,\n    { limit: 10 },\n  );\n  return rows;\n}\n"
)

func fetchFinding(line int) *jsv.Object { return found("array-repeated-find", "src/app.ts", line, "x") }

type recordedContextRow struct {
	Count    int
	Context  string
	Contexts []string
}

func performanceRows(t *testing.T, project string) []recordedContextRow {
	t.Helper()
	var document struct {
		Pillars map[string]struct{ Findings []recordedContextRow }
	}
	if err := json.Unmarshal([]byte(baselineText(t, project)), &document); err != nil {
		t.Fatal(err)
	}
	return document.Pillars["performance"].Findings
}

func TestBaselineContextSurvivesARewrap(t *testing.T) {
	project := writeProject(t, map[string]string{"src/app.ts": fetchSource})
	read := func() {
		wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, fetchFinding(2)), 1, 0, 0)
	}
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, fetchFinding(2)))
	rows := performanceRows(t, project)
	if len(rows) != 1 || len(rows[0].Contexts) != 1 || rows[0].Context != "" {
		t.Fatalf("rows %+v", rows)
	}
	read()
	writeSource(t, project, "src/app.ts", fetchRewrap)
	read()
	writeSource(t, project, "src/app.ts", strings.Replace(fetchRewrap, "limit: 10", "limit: 20", 1))
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, fetchFinding(2)), 0, 1, 1)

	// A baseline from before contexts were listed recorded a single one, and still matches a rewrap.
	recorded := baselineText(t, project)
	start, end := strings.Index(recorded, `"contexts": [`), 0
	end = start + strings.Index(recorded[start:], "]") + 1
	single := recorded[:start] + `"context": "` + rows[0].Contexts[0] + `"` + recorded[end:]
	writeSource(t, project, defaultBaselineFileName, single)
	writeSource(t, project, "src/app.ts", fetchRewrap)
	read()

	// An older baseline with no context matches the unchanged line only.
	older := strings.Replace(single, `"context": "`+rows[0].Contexts[0]+`"`, `"unused": 0`, 1)
	writeSource(t, project, defaultBaselineFileName, older)
	writeSource(t, project, "src/app.ts", fetchSource)
	read()
	writeSource(t, project, "src/app.ts", fetchRewrap)
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, fetchFinding(2)), 0, 1, 1)
}

func TestBaselineContextHidesOneFindingNotItsTwin(t *testing.T) {
	project := writeProject(t, map[string]string{"src/app.ts": fetchSource})
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, fetchFinding(2)))
	writeSource(t, project, "src/app.ts", fetchRewrap+fetchRewrap)
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, fetchFinding(2), fetchFinding(10)), 1, 1, 0)
}

func TestBaselineRowKeepsTheContextOfEachFunction(t *testing.T) {
	first := strings.Replace(fetchSource, "load", "first", 1)
	second := strings.Replace(fetchSource, "load", "second", 1)
	project := writeProject(t, map[string]string{"src/app.ts": first + second})
	findings := []*jsv.Object{fetchFinding(2), fetchFinding(6)}
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, findings...))
	rows := performanceRows(t, project)
	if len(rows) != 1 || rows[0].Count != 2 || len(rows[0].Contexts) != 2 {
		t.Fatalf("rows %+v in %s", rows, filepath.Join(project, defaultBaselineFileName))
	}
	writeSource(t, project, "src/app.ts", first+strings.Replace(fetchRewrap, "load", "second", 1))
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, findings...), 2, 0, 0)
}
