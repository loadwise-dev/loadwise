package tui

// Unused imports of one statement are removed by one edit when they are applied together, and that edit carries the
// rule's why-comment. The check previews each removal alone, so the edit a bulk apply would write is asked of a dry
// run of `loadwise fix` and shown with each of them.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix"
)

const (
	combinedChecker = "maint"
	combinedRule    = "unused-import"
	togetherHeading = "Applied together (F):"
)

// together is what a bulk apply writes for findings that share a statement.
type together struct {
	// ids are all the findings of the statement, which the edit was made for.
	ids      []string
	proposed *jsv.Object
}

// sharedStatements are the ids of the bulk-safe removals that start from the same lines, grouped.
func sharedStatements(findings []*Finding) [][]string {
	order := []string{}
	groups := map[string][]string{}
	for _, finding := range findings {
		if finding.CheckerShort != combinedChecker || finding.RuleID != combinedRule || finding.FixSafety != safetySafe {
			continue
		}
		generated, count := parsedFix(finding.raw.Get("fix"))
		if generated == nil || count != 1 {
			continue
		}
		changes, _ := generated.Array("changes")
		change, ok := changes[0].(*jsv.Object)
		if !ok {
			continue
		}
		line, _ := change.Int("line")
		key := change.Str("file") + "\x00" + formatNumber(float64(line)) + "\x00" + change.Str("before")
		if _, known := groups[key]; !known {
			order = append(order, key)
		}
		groups[key] = append(groups[key], finding.ID)
	}
	shared := [][]string{}
	for _, key := range order {
		if len(groups[key]) > 1 {
			shared = append(shared, groups[key])
		}
	}
	return shared
}

// previewTogether asks a dry run for the edits of the shared statements. It writes nothing; without an answer the
// findings keep their own previews, and a bulk apply that would write something else is refused.
func (fixer runFixer) previewTogether(findings []*Finding) map[string]together {
	groups := sharedStatements(findings)
	if len(groups) == 0 {
		return nil
	}
	var stdout strings.Builder
	session := fix.NewSession(fixer.cwd, fixer.packageRoot, fixer.node)
	session.Stdin, session.StdinTTY, session.StdoutTTY = nil, false, false
	session.Stdout, session.Stderr = &stdout, fixer.notes
	ids := slices.Concat(groups...)
	arguments := append(buildFixArgs(combinedChecker, ids, fixer.project), "--dry-run")
	if _, err := fix.Run(session, arguments); err != nil {
		return nil
	}
	value, err := jsv.Parse(stdout.String())
	if err != nil {
		return nil
	}
	report, ok := object(value)
	if !ok {
		return nil
	}
	proposed := map[string]*jsv.Object{}
	applied, _ := report.Array("applied")
	for _, entry := range applied {
		if finding, ok := object(entry); ok {
			if generated := finding.Object("fix"); generated != nil {
				proposed[findingID(finding)] = generated
			}
		}
	}
	previews := map[string]together{}
	for _, group := range groups {
		for _, id := range group {
			if proposed[id] != nil {
				previews[id] = together{ids: group, proposed: proposed[id]}
			}
		}
	}
	return previews
}

// showTogether adds the shared edit to the preview of each finding it covers.
func showTogether(report *Report, previews map[string]together) {
	for _, finding := range report.Findings {
		preview, ok := previews[finding.ID]
		if !ok || finding.CheckerShort != combinedChecker {
			continue
		}
		finding.together = &preview
		if diff := formats.FormatFixDiff(preview.proposed); diff != finding.FixDiff {
			finding.FixDiff += "\n" + togetherHeading + "\n" + diff
		}
	}
}

// previewedProcess is a check followed by the previews of its shared statements. Stopping it stops the check and
// gives up the previews, which write nothing.
type previewedProcess struct {
	check   Process
	done    chan struct{}
	stopped chan struct{}
	result  Result
}

func (p *previewedProcess) Wait() Result {
	select {
	case <-p.done:
		return p.result
	case <-p.stopped:
		return p.check.Wait()
	}
}

func (p *previewedProcess) Stop() {
	p.check.Stop()
	select {
	case <-p.stopped:
	default:
		close(p.stopped)
	}
}

// withPreview follows a check with the previews.
func (fixer runFixer) withPreview(check Process) Process {
	process := &previewedProcess{check: check, done: make(chan struct{}), stopped: make(chan struct{})}
	go func() {
		defer close(process.done)
		result := check.Wait()
		defer func() {
			// A failure here costs the previews only.
			_ = recover()
			process.result = result
		}()
		if report, err := parseScan(result, fixer.project.Directory, fixer.cwd); err == nil {
			result.Together = fixer.previewTogether(report.Findings)
		}
	}()
	return process
}
