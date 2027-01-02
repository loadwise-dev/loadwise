package checkrun

// The scan of a --fix command. It is asked for with LOADWISE_FIX_SCAN=1, and it prints, in place of a report,
// what the fix command applies:
//
//	{"fixScan": {"options": {<the fix options, by their names on the command line>}, "project": "<the scanned project, or the maintainability folder>",
//	  "directory": "<the folder that names the project in the fix history>", "incomplete": "<why no security fix is
//	  applied, or \"\">", "movedIds": ["<reliability id named to perf>"], "skippedFiles": [<file>],
//	  "findings": [<finding, with its fix>]}}

import (
	"cmp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const fixScanVariable = "LOADWISE_FIX_SCAN"

// controlledAutoplayReview is the contextual reason the accessibility media rules give for media with controls.
const controlledAutoplayReview = "Playback controls are present. Review whether the media should start by itself."

// fixScan is what one --fix scan collects.
type fixScan struct {
	// findings are the maintainability findings, once their edits are attached.
	findings []*jsv.Object
	// noChangedFiles is set when --staged or --changed-since selects no file.
	noChangedFiles bool
}

// fixReport is what the fix scan output says about the scanned project and what the scan found.
type fixReport struct {
	// project is nil when the report names none.
	project               *string
	directory, incomplete string
	movedIDs              []any
	// skipped is nil when the report lists no skipped files.
	skipped  any
	findings []*jsv.Object
}

func (s *standaloneRun) fixOutput(report fixReport) string {
	args := s.args
	ids := []any{}
	for _, id := range args.onlyIds() {
		ids = append(ids, id)
	}
	options := jsv.NewObject()
	options.Set("only", ids)
	for _, name := range []string{"yes", "comments", "no-comments", "no-format", "staged", "include-contextual"} {
		options.Set(name, args.Booleans[name])
	}
	options.Set("json", args.format == "json")
	options.Set("noChangedFiles", s.fix.noChangedFiles)
	if since := args.value("changed-since"); since != nil {
		options.Set("changed-since", *since)
	}
	options.Set("workspace", jskit.AnyItems(args.Multiples["workspace"]))
	options.Set("files", jskit.AnyItems(args.Positionals))

	items := make([]any, len(report.findings))
	for index, finding := range report.findings {
		items[index] = finding
	}
	scan := jsv.NewObject()
	scan.Set("options", options)
	if report.project != nil {
		scan.Set("project", *report.project)
	}
	scan.Set("directory", report.directory)
	scan.Set("incomplete", report.incomplete)
	scan.Set("movedIds", report.movedIDs)
	if report.skipped != nil {
		scan.Set("skippedFiles", report.skipped)
	}
	scan.Set("findings", items)
	output := jsv.NewObject()
	output.Set("fixScan", scan)
	return jsv.MustStringify(output, 0) + "\n"
}

// sourceFixScan finishes a perf, rel, sec or a11y report as applySourceFixes of cli-scan.ts, or main of
// security/cli.ts, does up to the first question.
func (s *standaloneRun) sourceFixScan(run finish.SourceRun) finish.Outcome {
	env, result := s.context.Env, run.Result
	ids := s.args.onlyIds()
	incomplete := ""
	if run.Pillar == "security" {
		var err error
		if incomplete, err = s.incompleteSecurityScan(result, len(ids) > 0); err != nil {
			return finish.Outcome{Code: invalidInputExitCode, Failure: err}
		}
	}
	root := env.FixRoot(run)
	env.AssignSourceIDs(finish.Findings(result), root)

	var outcome finish.Outcome
	var findings []*jsv.Object
	movedIDs := []any{}
	if len(ids) > 0 {
		offered := finish.Findings(result)
		if s.args.command == perfCommand {
			moved, err := s.movedReliabilityFindings(root, ids)
			if err != nil {
				return finish.Outcome{Code: invalidInputExitCode, Failure: err}
			}
			for _, finding := range moved {
				movedIDs = append(movedIDs, finding.Str("id"))
			}
			offered = slices.Concat(offered, moved)
		}
		// Named ids are explicit, so they reach contextual and ignored findings too.
		findings = chosenFindings(offered, ids)
		outcome.Stderr = run.AttachFixes(findings)
	} else {
		findings = env.SelectFixFindings(run)
		candidates := findings
		if s.args.Booleans["yes"] && s.args.command == a11yCommand {
			// An unattended run never applies the edits of media with playback controls, so none are built.
			candidates = slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
				return finding.Str("ruleId") == "a11y-media-autoplay" && finding.Str("contextualReason") == controlledAutoplayReview
			})
		}
		outcome.Stderr = run.AttachFixes(candidates)
	}
	if len(ids) == 0 && run.Pillar == reportNames[perfCommand] {
		findings = finish.UniquePostgresLookups(findings)
	}
	if len(ids) == 0 && run.Pillar == reportNames[relCommand] {
		findings = finish.UniquePoolTransactions(findings)
	}
	var project *string
	if run.Project != "" {
		project = &run.Project
	}
	outcome.Stdout = s.fixOutput(fixReport{project: project, directory: s.context.Plan.Children[0].Source.Source.Directory,
		incomplete: incomplete, movedIDs: movedIDs, skipped: result.Get("skippedFiles"), findings: findings})
	return outcome
}

// chosenFindings are the findings `ids` name, in the ids' order.
func chosenFindings(findings []*jsv.Object, ids []string) []*jsv.Object {
	byID := map[string]*jsv.Object{}
	for _, finding := range findings {
		byID[finding.Str("id")] = finding
	}
	chosen := []*jsv.Object{}
	for _, id := range ids {
		if finding, found := byID[id]; found && !slices.Contains(chosen, finding) {
			chosen = append(chosen, finding)
		}
	}
	return chosen
}

// movedReliabilityFindings are those `ids` name from a report made before reliability had its own checker, which
// `perf --fix --only` still applies.
func (s *standaloneRun) movedReliabilityFindings(root string, ids []string) ([]*jsv.Object, error) {
	result := jsv.NewObject()
	if err := appendRuleFindings(result, s.context.Plan.Children[0].Source.Findings); err != nil {
		return nil, err
	}
	findings := slices.DeleteFunc(finish.Findings(result), func(finding *jsv.Object) bool {
		return pillarOfFinding(finding) != reportNames[relCommand]
	})
	for _, finding := range findings {
		finding.Delete("pillar")
	}
	s.context.Env.AssignSourceIDs(findings, root)
	return slices.DeleteFunc(findings, func(finding *jsv.Object) bool { return !slices.Contains(ids, finding.Str("id")) }), nil
}

// incompleteSecurityScan is why no security fix is applied. Named ids authorize independent edits.
func (s *standaloneRun) incompleteSecurityScan(result *jsv.Object, named bool) (string, error) {
	if gap := finish.IncompleteDependencyCoverage(result, false); gap != "" || named {
		return gap, nil
	}
	projectFiles := s.context.Plan.Children[0].Source.SecurityFiles
	if projectFiles == nil {
		return "", nil
	}
	found, err := projectFiles()
	if err != nil || len(found.SkippedFiles) == 0 {
		return "", err
	}
	return "the scan skipped " + found.SkippedFiles[0].File, nil
}

// fixSelection is what prepareScanFixes and main of maintainability/cli.ts ask the builders for under --fix.
func (s *standaloneRun) fixSelection() fixSelection {
	ids := s.args.onlyIds()
	if len(ids) == 0 {
		return fixSelection{requested: true, all: s.args.Booleans["yes"], strictness: true}
	}
	selected := map[string]bool{}
	for _, id := range ids {
		selected[id] = true
	}
	return fixSelection{ids: selected, strictness: true, share: true}
}

// showEveryNamedFinding keeps contextual and low-impact findings in the report: named ids are explicit, so they reach
// them too.
func (s *standaloneRun) showEveryNamedFinding() {
	if s.fix == nil || len(s.args.onlyIds()) == 0 {
		return
	}
	s.context.check.Values.IncludeContextual = true
	s.context.check.Values.MinImpact = nil
}

// maintFixScan attaches the edits and keeps the findings. Named ids pay for their own edits only, unless a scope needs
// the other hunks to reserve those requiring individual approval.
func (s *standaloneRun) maintFixScan(attach func([]*jsv.Object)) func([]*jsv.Object) {
	return func(findings []*jsv.Object) {
		s.fix.findings = findings
		ids := s.args.onlyIds()
		if len(ids) > 0 && !s.args.changed && len(s.args.Multiples["workspace"]) == 0 {
			findings = slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
				return !slices.Contains(ids, finding.Str("id"))
			})
		}
		attach(findings)
	}
}

// maintFixOutput replaces a finished maintainability report with the fix scan; a scan that failed keeps its run.
func (s *standaloneRun) maintFixOutput(root string, report *jsv.Object, finished *text.ChildRun) {
	if s.fix.findings == nil {
		return
	}
	skipped := report.Get("skippedFiles")
	if jsv.IsUndefined(skipped) {
		skipped = nil
	}
	finished.Stdout = s.fixOutput(fixReport{project: &root, directory: root, movedIDs: []any{}, skipped: skipped,
		findings: s.fix.findings})
}

// namedIDs is the --fix-selection the scan plans for, so it reads the project as a fix does.
func (s *standaloneRun) namedIDs() *string {
	if s.fix == nil || s.args.command != maintCommand {
		return nil
	}
	selection := cmp.Or(strings.Join(s.args.onlyIds(), ","), "all")
	return &selection
}
