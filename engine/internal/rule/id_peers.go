package rule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

// AnalyzeWithIDPeers keeps the same ID inputs as a full report. Identical
// source lines with a finding of the same rule can change each other's
// declaration hashes and occurrence suffixes before visibility filtering.
func (a *Analyzer) AnalyzeWithIDPeers(context *Context) {
	a.AnalyzeFile(context)
	if len(context.Scan.ProofOnlyRules) == 0 || len(context.findings) == 0 ||
		(a.Pillar != "performance" && a.Pillar != "reliability" && a.Pillar != "security") {
		return
	}
	selected := map[string]bool{}
	for _, finding := range context.findings {
		id := finding.RuleID()
		if context.Scan.ProofOnly(id) && !context.Scan.SkipRules[id] && finding.String("contextualReason") == "" &&
			finding.String("confidence") == "confirmed" && evidence.Matches(id, finding.String("confidenceReason")) {
			selected[id] = true
		}
	}
	if len(selected) == 0 {
		return
	}
	// A single physical line can have multiple sites, so a repeated-text
	// precheck cannot decide whether rerunning these rules is necessary.
	replay := NewContext(a.idPeerScan(context.Scan, selected), context.Program, context.File, context.Pillar)
	replay.ReportedAs = context.ReportedAs
	a.AnalyzeFile(replay)
	context.addIDPeers(replay)
}

// Keep the original scan and its sync.Map intact. The checker and program
// caches stay shared, but guards, file state and rule selection are local.
func (a *Analyzer) idPeerScan(original *Scan, selected map[string]bool) *Scan {
	replay := &Scan{
		replayOf: original, CurrentDirectory: original.CurrentDirectory, CheckedDirectory: original.CheckedDirectory,
		ProgramCount: original.ProgramCount, Functions: original.Functions, SharesDiskAnswers: original.SharesDiskAnswers,
		FS: original.FS, Policy: original.Policy, ReviewFixes: original.ReviewFixes,
		Snapshot: original.Snapshot, SQLParser: original.SQLParser, ReliabilityRules: original.ReliabilityRules,
		OnlyUnits: original.OnlyUnits, OnlyRules: selected, SkipRules: map[string]bool{}, SkippedEntries: map[*Entry]bool{},
	}
	for hook := range a.Order {
		for _, entry := range Entries(hook) {
			replay.limitPeerEntry(entry)
		}
	}
	return replay
}

// Some entries serve several rules. Keep their callback when a single
// selected rule needs it, but leave unrelated rules out of the replay.
func (replay *Scan) limitPeerEntry(entry *Entry) {
	enabled := len(entry.Rules) == 0
	for _, ruleID := range entry.Rules {
		if replay.OnlyRules[ruleID] {
			enabled = true
		} else {
			replay.SkipRules[ruleID] = true
		}
	}
	if !enabled || replay.replayOf.SkippedEntries[entry] {
		replay.SkippedEntries[entry] = true
	}
}

// Restore just the collision groups. The planner sorts by position, but
// reports tied at a single position must also keep their dispatch order.
func (context *Context) addIDPeers(replay *Context) {
	type base struct {
		ruleID, file, selection string
		textID                  int
	}
	// Many calls can share one very long line. Intern it once per line
	// number so grouping costs do not multiply by the number of calls.
	lines := strings.Split(context.Text, "\n")
	byLine := map[int]int{}
	byText := map[string]int{}
	key := func(finding *Finding) base {
		id := finding.RuleID()
		if !replay.Scan.OnlyRules[id] {
			return base{}
		}
		line := finding.Line()
		textID := byLine[line]
		if textID == 0 {
			text := ""
			if line >= 1 && line <= len(lines) {
				text = jskit.Trim(lines[line-1])
			}
			textID = byText[text]
			if textID == 0 {
				textID = len(byText) + 1
				byText[text] = textID
			}
			byLine[line] = textID
		}
		return base{id, finding.File(), finding.String("fixSelectionKey"), textID}
	}
	type group struct {
		original, full []*Finding
		matched        int
	}
	groups := map[base]*group{}
	for _, finding := range context.findings {
		if id := key(finding); id.textID != 0 {
			if groups[id] == nil {
				groups[id] = &group{}
			}
			groups[id].original = append(groups[id].original, finding)
		}
	}
	for _, finding := range replay.findings {
		peers := groups[key(finding)]
		if peers == nil {
			continue
		}
		if peers.matched < len(peers.original) {
			previous := peers.original[peers.matched]
			if previous.Line() == finding.Line() && previous.Column() == finding.Column() && previous.String("confidenceReason") == finding.String("confidenceReason") {
				finding = previous
				peers.matched++
			}
		}
		peers.full = append(peers.full, finding)
	}
	var merged []*Finding
	for _, finding := range context.findings {
		peers := groups[key(finding)]
		if peers == nil || peers.matched != len(peers.original) || len(peers.full) <= len(peers.original) {
			merged = append(merged, finding)
		} else if finding == peers.original[0] {
			merged = append(merged, peers.full...)
		}
	}
	context.findings = merged
}
