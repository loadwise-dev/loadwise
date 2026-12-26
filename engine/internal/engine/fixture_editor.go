package engine

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func init() {
	rule.RegisterDirect(rule.Direct{Checker: markupPerf, Entry: "scanEditorMarkup", Unit: "H-perf-markup", Run: replayEditorMarkup})
}

func replayEditorMarkup(call *rule.DirectCall) ([]*rule.Finding, error) {
	input := markupInput{Mode: markupEditor}
	run := &KindRun{Scan: call.Scan, FS: call.Scan.FS}
	findings, _, err := input.analyze(run, call.Target)
	if err != nil {
		return nil, err
	}
	for _, finding := range findings {
		rebaseMarkupFinding(finding, call.OriginalTarget)
	}
	return findings, nil
}

// verifyFix scans HTML even when there is no TypeScript program. It reports
// absolute paths so a fix can be applied inside the temporary project.
func replayVerifiedHTML(golden *fixtureGolden, layout *fixtureLayout) ([]*rule.Finding, error) {
	findings, err := replayRegisteredDirect(golden, layout, &rule.Direct{Run: replayMarkup})
	if err != nil {
		return nil, err
	}
	// Keep Windows device paths out of the compiler's virtual file system.
	reported := layout.original + "/" + golden.Target
	if strings.Contains(golden.Root, "\\") {
		reported = strings.ReplaceAll(reported, "/", "\\")
	}
	for _, finding := range findings {
		finding.Set("file", reported)
	}
	return findings, nil
}
