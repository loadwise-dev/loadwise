package fix

// The findings a run works on, including the hidden ones. The scan is the check's own (internal/checkrun), in this
// process.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// safeOnlyVariable is set by the terminal screens: the ids they pass name fixes they showed as safe.
const safeOnlyVariable = "LOADWISE_TUI_SAFE_ONLY"

// scanRequest is one scan. A repeated scan of the same folder prints nothing a second time.
type scanRequest struct {
	checkers, scopeArgs []string
	action              string
	// selection is "all" or the ids whose more costly edits are built.
	selection string
	rules     []string
	repeated  bool
}

// scanReport is what `check --runs` answers.
type scanReport struct {
	runs                           []*jsv.Object
	notes                          []string
	projectConfig                  string
	uncheckedWorkspaces            []string
	skippedSources, readOnlyFolder bool
}

func texts(value []any) []string {
	items := make([]string, 0, len(value))
	for _, item := range value {
		if item, ok := item.(string); ok {
			items = append(items, item)
		}
	}
	return items
}

func readScanReport(output string) (*scanReport, error) {
	parsed, err := jsv.Parse(output)
	object, _ := parsed.(*jsv.Object)
	if err != nil || object == nil {
		return nil, errors.New("The fix scan returned no readable report.")
	}
	facts := object.Object("facts")
	runs, _ := object.Array("runs")
	notes, _ := object.Array("notes")
	unchecked, _ := facts.Array("uncheckedWorkspaces")
	report := &scanReport{notes: texts(notes), projectConfig: facts.Str("projectConfig"), uncheckedWorkspaces: texts(unchecked)}
	report.skippedSources, _ = facts.Bool("skippedSources")
	report.readOnlyFolder, _ = facts.Bool("readOnlyProjects")
	for _, run := range runs {
		if run, ok := run.(*jsv.Object); ok {
			report.runs = append(report.runs, run)
		}
	}
	return report, nil
}

// requireFixCoverage: the folder's layout can leave sources unread that hold callers a fix breaks, and the scan then
// refuses to be one for fixes.
func (report *scanReport) requireFixCoverage(directory string) error {
	switch {
	case report.readOnlyFolder:
		return usage("To apply fixes, select an individual project or declare its workspace in the root manifest.")
	case len(report.uncheckedWorkspaces) > 0:
		return usage("Workspace packages are missing a source config: " + strings.Join(report.uncheckedWorkspaces, ", ") + ". No fixes applied.")
	case report.skippedSources:
		return usage("No tsconfig.json or jsconfig.json in " + directory + " covers the sources under nested project configs. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.")
	}
	return nil
}

func (report *scanReport) runOf(checker string) *jsv.Object {
	for _, run := range report.runs {
		if run.Str("checker") == checker {
			return run
		}
	}
	return nil
}

// printNotes prints check's own notes, without those a checker that does not apply already carries in its run.
func (report *scanReport) printNotes(session *Session) {
	carried := map[string]bool{}
	for _, run := range report.runs {
		if run.Str("notApplicable") != "" {
			for line := range strings.SplitSeq(run.Str("stderr"), "\n") {
				carried[line] = true
			}
		}
	}
	for _, note := range report.notes {
		if !carried[note] {
			session.warn(note)
		}
	}
}

func (session *Session) printScanScope(check *lwconfig.CheckOptions, action string) error {
	from, err := fixwrite.RealTarget(session.Cwd)
	if err != nil {
		return err
	}
	to, err := fixwrite.RealTarget(check.Directory)
	if err != nil {
		return err
	}
	options := text.CheckOptions{ProjectPath: system.RelativePosix(from, to), Values: text.CheckValues{
		Staged: check.Values.Staged, Uncommitted: check.Values.Uncommitted, ChangedSince: check.Values.ChangedSince,
		Workspace: check.Values.Workspace, Config: check.Values.Config}}
	if options.ProjectPath == "" {
		options.ProjectPath = "."
	}
	for _, name := range check.Selected {
		options.Selected = append(options.Selected, *checkerFor(name))
	}
	session.print(text.ScanScope(options, action))
	return nil
}

func onlyArgument(checkers []string) []string {
	if checkers == nil {
		return nil
	}
	return []string{"--only", strings.Join(checkers, ",")}
}

// runCheck is the check's answer. A check that ends before any checker runs fails with its own error text.
func (session *Session) runCheck(request scanRequest, checkers []string) (*scanReport, error) {
	argv := slices.Concat([]string{"check", "--runs", "--json"}, request.scopeArgs, onlyArgument(checkers),
		[]string{"--fix-selection", request.selection})
	result, err := checkrun.Run(checkrun.Options{Cwd: session.Cwd, Argv: argv, Getenv: os.Getenv, PackageRoot: session.PackageRoot})
	var failure *plan.Error
	switch {
	case errors.As(err, &failure):
		return nil, usage(withoutFinalNewline(failure.Stderr()))
	case err != nil:
		stderr, _ := checkrun.UnexpectedFailure(err, argv, os.Getenv)
		return nil, usage(withoutFinalNewline(stderr))
	case result.Code != 0:
		return nil, usage(withoutFinalNewline(result.Stderr))
	}
	return readScanReport(result.Stdout)
}

func withoutFinalNewline(text string) string {
	return strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
}

// scan returns every finding of the selected checkers. It fails when a checker's scan is not complete, so no fix is
// applied on a partial report.
func (session *Session) scan(request scanRequest) ([]*jsv.Object, error) {
	check, err := lwconfig.ParseCheckArgs(slices.Concat([]string{"--json"}, request.scopeArgs, onlyArgument(request.checkers)), session.Cwd, os.Getenv)
	if err != nil {
		return nil, err
	}
	for _, note := range check.Notes {
		session.warn(note)
	}
	checkers := request.checkers
	if checkers == nil && request.rules != nil {
		// Each rule belongs to one checker, so the checkers that cannot report it are skipped.
		owners := map[string]bool{}
		for _, rule := range request.rules {
			owners[lwconfig.PillarOfRule(rule)] = true
		}
		check.Selected = slices.DeleteFunc(slices.Clone(check.Selected), func(name string) bool { return !owners[checkerFor(name).JSONKey] })
		checkers = check.Selected
	}
	if request.action != "" && !request.repeated {
		if err := session.printScanScope(check, request.action); err != nil {
			return nil, err
		}
	}
	if len(check.Selected) == 0 {
		return nil, nil
	}
	report, err := session.runCheck(request, checkers)
	if err != nil {
		return nil, err
	}
	if err := report.requireFixCoverage(check.Directory); err != nil {
		return nil, err
	}
	if !request.repeated {
		report.printNotes(session)
		for _, name := range check.Selected {
			if run := report.runOf(name); run != nil {
				session.printError(text.TerminalSafe(run.Str("stderr")))
			}
		}
	}
	return session.findingsOf(report, check)
}

func (session *Session) findingsOf(report *scanReport, check *lwconfig.CheckOptions) ([]*jsv.Object, error) {
	var findings []*jsv.Object
	for _, name := range check.Selected {
		checker, run := checkerFor(name), report.runOf(name)
		switch {
		case run != nil && run.Str("notApplicable") != "":
			continue
		case run == nil && report.projectConfig == "":
			return nil, fmt.Errorf("No tsconfig.json or jsconfig.json in %s, so the %s checker cannot run. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.", check.Directory, checker.Title)
		}
		reported, complete := completedFindings(run)
		if !complete {
			return nil, fmt.Errorf("The %s scan did not complete. No fixes applied.", checker.Title)
		}
		root := session.Cwd
		if name == "maint" {
			root = check.Directory
		}
		if err := projectFindings(reported, name, root, check.Directory); err != nil {
			return nil, err
		}
		findings = append(findings, reported...)
	}
	return findings, nil
}

func completedFindings(run *jsv.Object) ([]*jsv.Object, bool) {
	if run == nil {
		return nil, false
	}
	if code, ok := run.Int("code"); !ok || code != 0 && code != 1 {
		return nil, false
	}
	parsed, err := jsv.Parse(run.Str("stdout"))
	report, _ := parsed.(*jsv.Object)
	if err != nil || report == nil {
		return nil, false
	}
	items, isList := report.Array("findings")
	findings := make([]*jsv.Object, 0, len(items))
	for _, item := range items {
		finding, _ := item.(*jsv.Object)
		if finding == nil {
			return nil, false
		}
		_, hasRule := finding.String("ruleId")
		_, hasMessage := finding.String("message")
		if !hasRule || !hasMessage {
			return nil, false
		}
		findings = append(findings, finding)
	}
	return findings, isList
}

// projectFindings names the checker in each finding and makes its paths relative to the scanned folder, whichever
// folder the checker reported them from.
func projectFindings(findings []*jsv.Object, checker, reportRoot, directory string) error {
	for _, finding := range findings {
		finding.Set("checker", checker)
	}
	if reportRoot == directory {
		return nil
	}
	projectRoot, err := fixwrite.RealTarget(directory)
	if err != nil {
		return err
	}
	relocate := func(object *jsv.Object, key string) {
		if file, ok := object.String(key); ok && file != "" {
			object.Set(key, system.RelativePosix(projectRoot, fixwrite.Resolve(reportRoot, file)))
		}
	}
	relocateEach := func(object *jsv.Object, key string) {
		items, _ := object.Array(key)
		for _, item := range items {
			if item, ok := item.(*jsv.Object); ok {
				relocate(item, "file")
			}
		}
	}
	for _, finding := range findings {
		relocate(finding, "file")
		relocateEach(finding, "trace")
		relocateEach(finding, "related")
		generated := finding.Object("fix")
		if generated == nil {
			continue
		}
		relocateEach(generated, "changes")
		snapshot := generated.Object("sourceSnapshot")
		if snapshot == nil {
			continue
		}
		files, _ := snapshot.Array("files")
		for index, file := range files {
			if file, ok := file.(string); ok {
				files[index] = system.RelativePosix(projectRoot, fixwrite.Resolve(reportRoot, file))
			}
		}
		if membership := snapshot.Object("membership"); membership != nil {
			if relocate(membership, "root"); membership.Str("root") == "" {
				membership.Set("root", ".")
			}
		}
	}
	return nil
}

// doubtCheck is true for a finding the code itself makes doubtful: test source, reviewed line, dismissal or saved
// verdict.
func (session *Session) doubtCheck(directory string) func(*jsv.Object) bool {
	classify := checkrun.StandaloneEnv(session.Cwd).TestWriteClassifier()
	return func(finding *jsv.Object) bool {
		reason := finding.Get("contextualReason")
		if !jsv.Truthy(reason) {
			return false
		}
		if !finish.IsDefaultHidingReason(reason) {
			return true
		}
		// The default hiding reason takes the place of the test source one, so ask for that one again.
		file, hasFile := finding.String("file")
		return hasFile && classify(fixwrite.Resolve(directory, file), finding.Str("ruleId")) != ""
	}
}

// ofNamedRules: naming a hidden rule asks for its findings as if the rule were shown; nothing else becomes visible.
func (session *Session) ofNamedRules(findings []*jsv.Object, directory string) []*jsv.Object {
	isDoubtful := session.doubtCheck(directory)
	return slices.DeleteFunc(findings, func(finding *jsv.Object) bool {
		switch rule := finding.Str("ruleId"); {
		case !jsv.Truthy(finding.Get("contextualReason")):
			return false
		case finish.IsRuleHiddenByDefault(rule):
			return isDoubtful(finding)
		default:
			return !finish.IsMaintainabilityContract(rule)
		}
	})
}

// holdDoubtful: a bulk run must not apply a doubtful finding's edit, so it waits for --id like any fix that has to be
// chosen by itself.
func (session *Session) holdDoubtful(findings []*jsv.Object, directory string) (shown []*jsv.Object, held map[*jsv.Object]bool) {
	isDoubtful := session.doubtCheck(directory)
	held = map[*jsv.Object]bool{}
	for _, finding := range findings {
		if finding.Object("fix") != nil && isDoubtful(finding) {
			finding = withSelectionRequired(finding)
			held[finding] = true
		}
		shown = append(shown, finding)
	}
	return shown, held
}

// scanFindings are the findings to work on, and whether lower-confidence ones are among them.
func (session *Session) scanFindings(c *command) (findings []*jsv.Object, contextual bool, err error) {
	request := scanRequest{checkers: c.selected, scopeArgs: c.scopeArgs, selection: "all", rules: c.rules}
	switch {
	case c.json || c.handoff || c.patch || c.pythonPreviewHash != "":
	case c.dryRun:
		request.action = "Previewing fixes"
	case c.interactive:
		request.action = "Reviewing fixes"
	default:
		request.action = "Applying fixes"
	}
	if c.pythonPreviewHash != "" {
		request.checkers = []string{"maint"}
	}
	if c.interactive {
		// Approval happens after the scan. No sibling removals have been selected yet.
		request.selection = ""
	} else if c.ids != nil {
		request.selection = strings.Join(c.ids, ",")
	}
	scan := func(contextual bool) ([]*jsv.Object, error) {
		asked := request
		if contextual {
			asked.scopeArgs = append(slices.Clone(c.scopeArgs), "--include-contextual")
		}
		request.repeated = true
		return session.scan(asked)
	}
	namesHiddenRule := slices.ContainsFunc(c.rules, finish.IsRuleHiddenByDefault)
	contextual = c.allFindings || namesHiddenRule
	if findings, err = scan(contextual); err != nil {
		return nil, false, err
	}
	// Naming an id is an explicit choice, so look among the hidden findings before calling it absent.
	if !contextual && slices.ContainsFunc(c.ids, func(id string) bool { return countOf(findings, id) == 0 }) {
		contextual = true
		if findings, err = scan(true); err != nil {
			return nil, false, err
		}
	}
	if namesHiddenRule && !c.allFindings && c.ids == nil {
		findings = session.ofNamedRules(findings, c.scope.Directory)
	}
	return findings, contextual, nil
}

func countOf(findings []*jsv.Object, id string) int {
	count := 0
	for _, finding := range findings {
		if finding.Str("id") == id {
			count++
		}
	}
	return count
}

// selected are the findings the run was asked for.
func (c *command) selectedOf(scanned []*jsv.Object) ([]*jsv.Object, error) {
	findings := scanned
	if c.rules != nil {
		findings = slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
			return !slices.Contains(c.rules, finding.Str("ruleId"))
		})
	}
	if c.ids == nil {
		return finish.UniquePostgresLookups(findings), nil
	}
	for _, id := range c.ids {
		switch count := countOf(findings, id); {
		case count == 0:
			return nil, fmt.Errorf("Invalid --id: #%s is absent from the selected scan. Run loadwise check to refresh the IDs.", id)
		case count > 1:
			return nil, fmt.Errorf("Invalid --id: #%s is ambiguous. Narrow the scan with --only.", id)
		}
	}
	selected := slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
		return !slices.Contains(c.ids, finding.Str("id"))
	})
	// Validate every requested boundary first, then apply a shared repair once.
	return finish.UniquePoolTransactions(selected), nil
}

// requireSafe: the terminal screens name ids to keep the selection, not to approve an edit that is no longer safe.
func requireSafe(findings []*jsv.Object, ids []string) error {
	if os.Getenv(safeOnlyVariable) != "1" {
		return nil
	}
	for _, finding := range findings {
		generated := finding.Object("fix")
		if generated == nil || finding.Get("fixable") == false || len(changeObjects(generated)) == 0 ||
			generated.Str("safety") != "safe" || NeedsReview(generated) {
			return usage("The selected safe fixes changed. Rescan and review them before applying.")
		}
	}
	if len(ids) == 0 || len(findings) != len(ids) {
		return usage("The selected safe fixes changed. Rescan and review them before applying.")
	}
	return nil
}
