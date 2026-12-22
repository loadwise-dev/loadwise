package finish

import "github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"

// SelectFixFindings is what applySourceFixes of cli-scan.ts, and runFixMode of security/cli.ts, offer for fixing: the
// findings the report would show, without its baseline. Unlike the report, only security orders them by impact. Their
// ids are assigned already.
func (e *Env) SelectFixFindings(run SourceRun) []*jsv.Object {
	if run.Pillar == "security" {
		return e.SelectSecurityFindings(run.Result, run.Skipped, run.selectOptions())
	}
	findings := e.SelectSourceFindings(run.Result, run.Skipped, run.selectOptions())
	return FilterMinImpact(AnnotateImpact(findings, rules().Pillars[run.Pillar].ImpactByRule), run.MinImpact)
}

// FixRoot is findingRoot, the folder finding ids are relative to.
func (e *Env) FixRoot(run SourceRun) string { return e.findingRoot(run) }
