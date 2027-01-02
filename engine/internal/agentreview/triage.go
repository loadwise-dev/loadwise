package agentreview

// `agent triage`: scans the project and lists the findings that need a judgement only project context can give, each
// with its code, a decision checklist and the outcome shape `agent verify --outcomes` accepts.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// TriageUsage is also what `agent forget` prints.
const TriageUsage = "Usage: loadwise agent triage [directory] [--json] [--only <checkers>] [--include-review-first]\n" +
	"       [--staged | --uncommitted | --changed-since <git-ref>] [--outcomes <outcomes.json>]\n" +
	"       loadwise agent forget [--rule <rule-id>] [--file <path>]"

const (
	excerptRadius = 8
	// maxScanOutputBytes is defaultMaxOutputBytes of lib/shared/reporting/child-output.ts.
	maxScanOutputBytes = 64 * 1024 * 1024
	maxSafeSkips       = 1<<53 - 1
)

// PackageRoot and BeforeScan are set by the program that runs the scan in this process.
var (
	PackageRoot = func() string { return os.Getenv("LOADWISE_PACKAGE_ROOT") }
	BeforeScan  = func() {}
)

// On the fresh holdout, agent verdicts raised the precision of every checker, so every checker's findings are judged.
func allCheckers() []string {
	var names []string
	for _, checker := range fixhistory.Checkers() {
		names = append(names, checker.Name)
	}
	return names
}

func reportName(checker string) string {
	for _, known := range fixhistory.Checkers() {
		if known.Name == checker {
			return known.JSONKey
		}
	}
	return ""
}

func selectedCheckers(only *string) ([]string, error) {
	if only == nil {
		return allCheckers(), nil
	}
	var names []string
	for name := range strings.SplitSeq(*only, ",") {
		name = jskit.Trim(name)
		if reportName(name) == "" {
			return nil, failf("Unknown checker in --only: %s. Use perf, rel, maint, sec or a11y.", name)
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

func criteriaFor(ruleID, checker string) decisionCriteria {
	if known, ok := ruleCriteria[ruleID]; ok {
		return known
	}
	switch {
	case strings.HasSuffix(ruleID, "-query-in-loop"):
		return queryInLoopCriteria
	case checker == "perf":
		return performanceDefaultCriteria
	case checker == "rel":
		return reliabilityDefaultCriteria
	}
	return otherDefaultCriteria
}

type triageOptions struct {
	cwd                string
	checkers           []string
	includeReviewFirst bool
	// fileBase is the folder triage paths are relative to.
	fileBase string
	// findingRoots are the folders checkers' finding paths are relative to, when not fileBase.
	findingRoots map[string]string
	// falsePositiveIDs are findings the agent has judged false positives in this session, before they are saved.
	falsePositiveIDs map[string]bool
}

func (options triageOptions) findingRoot(checker string) string {
	if root := options.findingRoots[checker]; root != "" {
		return root
	}
	return options.fileBase
}

type verdictSource struct {
	text  string
	real  string
	lines []string
}

type triageSources struct {
	// credentialLines are the lines each file's credential findings flag, by absolute path, so an excerpt around another
	// finding hides them.
	credentialLines map[string]map[int]bool
	files           map[string]*verdictSource
	contexts        map[[3]string]string
}

func siteOf(real string, finding *jsv.Object) [3]string {
	return [3]string{real, jsString(finding.Get("line")), jsString(finding.Get("column"))}
}

func (sources *triageSources) source(file string) *verdictSource {
	if found, seen := sources.files[file]; seen {
		return found
	}
	var found *verdictSource
	if real, text, ok := readVerdictSource(file); ok {
		found = &verdictSource{text: text, real: real, lines: splitLines(text)}
	}
	sources.files[file] = found
	return found
}

// readContexts reads the context hashes of all the sites in one pass, ahead of the findings that ask for them.
func (sources *triageSources) readContexts(sites []*jsv.Object) {
	var locations []checkrun.Location
	var keys [][3]string
	texts := map[string]string{}
	for _, site := range sites {
		line, _ := site.Int("line")
		if line == 0 {
			continue
		}
		source := sources.source(site.Str("file"))
		if source == nil {
			continue
		}
		location := checkrun.Location{File: source.real, Line: line}
		if column, ok := site.Int("column"); ok {
			location.Column = &column
		}
		locations = append(locations, location)
		keys = append(keys, siteOf(source.real, site))
		texts[source.real] = source.text
	}
	for index, anchor := range checkrun.Anchors(locations, texts, true) {
		if anchor.ContextFingerprint != nil {
			sources.contexts[keys[index]] = *anchor.ContextFingerprint
		}
	}
}

func excerptAt(file string, line int, ruleID string, sources *triageSources, source *verdictSource) (excerpt *jsv.Object, withheld bool) {
	excerpt = jsv.NewObject(jsv.Member{Key: "startLine", Value: float64(line)}, jsv.Member{Key: "lines", Value: []any{}})
	if reason := withheldExcerptReason(ruleID, file); reason != "" {
		excerpt.Set("withheld", reason)
		return excerpt, true
	}
	if source == nil {
		return excerpt, false
	}
	startLine := max(1, line-excerptRadius)
	end := min(len(source.lines), line+excerptRadius)
	lines := []any{}
	if startLine-1 < end {
		for _, redacted := range redactExcerpt(source.lines[startLine-1:end], startLine, sources.credentialLines[file]) {
			lines = append(lines, redacted)
		}
	}
	excerpt.Set("startLine", float64(startLine))
	excerpt.Set("lines", lines)
	return excerpt, false
}

// needsJudgement: every current finding does; review-first findings join them only when asked for.
func needsJudgement(finding *jsv.Object, includeReviewFirst bool) bool {
	reason := finding.Get("contextualReason")
	if finish.IsDefaultHidingReason(reason) {
		return includeReviewFirst
	}
	return !jsv.Truthy(reason)
}

func triageItem(finding *jsv.Object, checker string, options triageOptions, sources *triageSources) *jsv.Object {
	line, _ := finding.Int("line")
	if _, valid := identity(finding, checker); !valid || finding.Str("file") == "" || !isPosition(finding.Get("line")) {
		return nil
	}
	ruleID := finding.Str("ruleId")
	absolute := resolve(options.fileBase, finding.Str("file"))
	source := sources.source(absolute)
	excerpt, withheld := excerptAt(absolute, line, ruleID, sources, source)
	item := jsv.NewObject(
		jsv.Member{Key: "id", Value: finding.Get("id")},
		jsv.Member{Key: "checker", Value: checker},
		jsv.Member{Key: "ruleId", Value: ruleID},
		jsv.Member{Key: "file", Value: finding.Get("file")},
		jsv.Member{Key: "line", Value: finding.Get("line")},
	)
	if column := finding.Get("column"); jsv.Truthy(column) {
		item.Set("column", column)
	}
	item.Set("message", finding.Get("message"))
	item.Set("reviewFirst", finish.IsDefaultHidingReason(finding.Get("contextualReason")))
	item.Set("excerpt", excerpt)
	// A hash of a credential line could be guessed offline, so withheld excerpts carry none.
	if !withheld && source != nil && line >= 1 && line <= len(source.lines) {
		item.Set("lineHash", checkrun.HashVerdictLine(source.lines[line-1]))
		key := siteOf(source.real, finding)
		if _, read := sources.contexts[key]; !read {
			sources.readContexts([]*jsv.Object{spread(finding, jsv.NewObject(jsv.Member{Key: "file", Value: absolute}))})
		}
		if hash := sources.contexts[key]; hash != "" {
			item.Set("contextHash", hash)
		}
	}
	criteria := criteriaFor(ruleID, checker)
	item.Set("checklist", []any{
		checkrun.Verification(finding), "Act on it when: " + criteria.actWhen, "Not worth it when: " + criteria.skipWhen,
	})
	return item
}

// relocated restates a finding's paths relative to fileBase, the one base every triage item, verdict and trace site uses.
func relocated(finding *jsv.Object, findingRoot, fileBase string) *jsv.Object {
	if resolve(fileBase, findingRoot) == resolve(fileBase, fileBase) {
		return finding
	}
	fromBase := func(file string) string { return relativePosix(fileBase, resolve(findingRoot, file)) }
	moved := spread(finding)
	if file := finding.Str("file"); file != "" {
		moved.Set("file", fromBase(file))
	}
	if trace, ok := finding.Array("trace"); ok {
		steps := []any{}
		for _, entry := range trace {
			if step, isObject := entry.(*jsv.Object); isObject {
				copied := spread(step)
				copied.Set("file", fromBase(step.Str("file")))
				entry = copied
			}
			steps = append(steps, entry)
		}
		moved.Set("trace", steps)
	}
	return moved
}

// findingList is the findings of a checker's report, or false when it is not a list of findings.
func findingList(result jsv.Value) ([]*jsv.Object, bool) {
	section, ok := result.(*jsv.Object)
	if !ok {
		return nil, false
	}
	listed, ok := section.Array("findings")
	if !ok {
		return nil, false
	}
	found := make([]*jsv.Object, len(listed))
	for index, entry := range listed {
		finding, isObject := entry.(*jsv.Object)
		if !isObject {
			return nil, false
		}
		if _, hasRule := finding.String("ruleId"); !hasRule {
			return nil, false
		}
		found[index] = finding
	}
	return found, true
}

func sectionOf(report jsv.Value, checker string) jsv.Value {
	if object, ok := report.(*jsv.Object); ok {
		return object.Get(reportName(checker))
	}
	return jsv.Undefined
}

// sitesToJudge is where verdicts and triage items will ask for a context hash.
func sitesToJudge(report jsv.Value, options triageOptions) []*jsv.Object {
	var sites []*jsv.Object
	for _, checker := range options.checkers {
		listed, _ := findingList(sectionOf(report, checker))
		for _, finding := range listed {
			file := finding.Str("file")
			if file == "" || !needsJudgement(finding, options.includeReviewFirst) {
				continue
			}
			sites = append(sites, judgedSite(finding, resolve(options.findingRoot(checker), file)))
		}
	}
	return sites
}

// judgedSite is the finding's place, with its file as resolved.
func judgedSite(finding *jsv.Object, file string) *jsv.Object {
	site := jsv.NewObject(jsv.Member{Key: "file", Value: file})
	for _, key := range []string{"line", "column", "ruleId", "id"} {
		if finding.Has(key) {
			site.Set(key, finding.Get(key))
		}
	}
	return site
}

type traceLog struct {
	traceSites   map[string][]traceSite
	sessionOrder []string
	session      map[string]falsePositiveVerdict
}

// note keeps the places a finding's trace passes through, for saved verdicts that no longer carry them, and the finding
// itself when the agent has just judged it a false positive.
func (log *traceLog) note(finding *jsv.Object, options triageOptions) {
	file := finding.Str("file")
	line, _ := finding.Int("line")
	if file == "" || line == 0 {
		return
	}
	flagged := traceSite{resolve(options.fileBase, file), line}
	var steps []traceSite
	trace, _ := finding.Array("trace")
	for _, entry := range trace {
		if step, ok := entry.(*jsv.Object); ok {
			stepLine, _ := step.Int("line")
			steps = append(steps, traceSite{resolve(options.fileBase, step.Str("file")), stepLine})
		}
	}
	ruleID := finding.Str("ruleId")
	key := siteKey(ruleID, flagged)
	if len(steps) > 0 {
		log.traceSites[key] = steps
	}
	if id := finding.Str("id"); id != "" && options.falsePositiveIDs[id] {
		if _, known := log.session[key]; !known {
			log.sessionOrder = append(log.sessionOrder, key)
		}
		log.session[key] = falsePositiveVerdict{ruleID, append([]traceSite{flagged}, steps...)}
	}
}

func (log *traceLog) suggestions(fileBase string) ([]*modelSuggestion, error) {
	var verdicts []falsePositiveVerdict
	seen := map[string]bool{}
	for _, key := range log.sessionOrder {
		verdicts = append(verdicts, log.session[key])
		seen[key] = true
	}
	for _, verdict := range savedFalsePositives(fileBase, log.traceSites) {
		if key := siteKey(verdict.ruleID, verdict.sites[0]); !seen[key] {
			seen[key] = true
			verdicts = append(verdicts, verdict)
		}
	}
	return suggestModels(verdicts, fixhistory.FindProjectRoot(fileBase))
}

// credentialLinesIn counts every credential finding in the report, contextual or remembered ones included: the scan saw
// a credential.
func credentialLinesIn(report jsv.Value, options triageOptions) map[string]map[int]bool {
	credentialLines := map[string]map[int]bool{}
	for _, checker := range allCheckers() {
		listed, _ := findingList(sectionOf(report, checker))
		for _, finding := range listed {
			file := finding.Str("file")
			line, _ := finding.Int("line")
			if !credentialRules[finding.Str("ruleId")] || file == "" || line == 0 {
				continue
			}
			absolute := resolve(options.findingRoot(checker), file)
			if credentialLines[absolute] == nil {
				credentialLines[absolute] = map[int]bool{}
			}
			credentialLines[absolute][line] = true
		}
	}
	return credentialLines
}

// reportedSkipCount is false for a count the report does not state properly.
func reportedSkipCount(section *jsv.Object) (int, bool) {
	if !section.Has("skippedFiles") {
		return 0, true
	}
	switch skipped := section.Get("skippedFiles").(type) {
	case []any:
		return len(skipped), true
	case float64:
		if skipped >= 0 && skipped <= maxSafeSkips && skipped == float64(int(skipped)) {
			return int(skipped), true
		}
	}
	return 0, false
}

func checkerFindings(result jsv.Value) (listed []*jsv.Object, skipped int, incomplete bool) {
	section, ok := result.(*jsv.Object)
	if !ok {
		return nil, 0, true
	}
	skipped, stated := reportedSkipCount(section)
	listed, ok = findingList(result)
	if !ok {
		return nil, skipped, true
	}
	return listed, skipped, !stated || skipped != 0
}

func isNotApplicable(name string, result, detail jsv.Value) bool {
	coverage, ok := detail.(*jsv.Object)
	if (result != nil && !jsv.IsUndefined(result)) || !ok || coverage.Str("status") != "not-applicable" || coverage.Has("exitCode") {
		return false
	}
	reason := coverage.Str("reason")
	return (name == "accessibility" && reason == "no-frontend-sources") ||
		(name == "maintainability" && reason == "no-supported-sources")
}

type triageReport struct {
	findings    []*jsv.Object
	remembered  int
	suggestions []*modelSuggestion
	incomplete  []string
	value       *jsv.Object
}

func outcomeShape() *jsv.Object {
	example := jsv.NewObject(jsv.Member{Key: "outcomes", Value: []any{jsv.NewObject(
		jsv.Member{Key: "checker", Value: "perf"},
		jsv.Member{Key: "id", Value: "<finding id>"},
		jsv.Member{Key: "status", Value: "false-positive"},
		jsv.Member{Key: "evidence", Value: "<what the code shows>"},
	)}})
	return jsv.NewObject(
		jsv.Member{Key: "statuses", Value: jskit.AnyItems(statuses)},
		jsv.Member{Key: "example", Value: example},
		jsv.Member{Key: "record", Value: recordCommand},
		jsv.Member{Key: "remembered", Value: "Saved false-positive and intentional outcomes hold the finding back on later scans until its line changes."},
	)
}

const recordCommand = "loadwise agent verify --save --outcomes outcomes.json triage.json"

// buildTriage builds the triage report from a combined `check --json --include-contextual` report.
func buildTriage(report jsv.Value, options triageOptions) (*triageReport, error) {
	triage := &triageReport{findings: []*jsv.Object{}, incomplete: []string{}}
	object, _ := report.(*jsv.Object)
	var coverage *jsv.Object
	malformedCoverage := false
	if object != nil && object.Has("_coverage") {
		coverage = object.Object("_coverage")
		malformedCoverage = coverage == nil
	}
	sites := sitesToJudge(report, options)
	// A cached report can predate a verdict saved since; apply current verdicts on top of it.
	remembered := checkrun.VerdictLookup(options.fileBase, sites)
	skipped := 0
	skippedByChecker := jsv.NewObject()
	log := &traceLog{traceSites: map[string][]traceSite{}, session: map[string]falsePositiveVerdict{}}
	confirmed := []*jsv.Object{}
	sources := &triageSources{
		credentialLines: credentialLinesIn(report, options),
		files:           map[string]*verdictSource{},
		contexts:        map[[3]string]string{},
	}
	sources.readContexts(sites)
	for _, checker := range options.checkers {
		name := reportName(checker)
		result := sectionOf(report, checker)
		var detail jsv.Value = jsv.Undefined
		if coverage != nil {
			detail = coverage.Get(name)
		}
		// A checker with nothing to scan, such as accessibility in a project without frontend sources, is complete.
		if isNotApplicable(name, result, detail) {
			continue
		}
		listed, checkerSkipped, incomplete := checkerFindings(result)
		if checkerSkipped != 0 {
			skippedByChecker.Set(checker, float64(checkerSkipped))
			skipped += checkerSkipped
		}
		for _, reported := range listed {
			finding := relocated(reported, options.findingRoot(checker), options.fileBase)
			log.note(finding, options)
			reason := finding.Get("contextualReason")
			held := !jsv.Truthy(reason) && remembered(finding) != ""
			if text, ok := reason.(string); held || ok && strings.HasPrefix(text, checkrun.VerdictReasonPrefix) {
				triage.remembered++
				continue
			}
			if !needsJudgement(finding, options.includeReviewFirst) {
				continue
			}
			item := triageItem(finding, checker, options, sources)
			if item == nil {
				incomplete = true
				continue
			}
			if finding.Str("confidence") == "confirmed" {
				confirmed = append(confirmed, item)
			} else {
				triage.findings = append(triage.findings, item)
			}
		}
		if incomplete || malformedCoverage || !jsv.IsUndefined(detail) {
			triage.incomplete = append(triage.incomplete, checker)
		}
	}
	// A rule's confirmation is the strongest evidence a hidden finding carries, so those items come first.
	triage.findings = append(confirmed, triage.findings...)
	suggestions, err := log.suggestions(options.fileBase)
	if err != nil {
		return nil, err
	}
	triage.suggestions = suggestions
	items, models := []any{}, []any{}
	for _, item := range triage.findings {
		items = append(items, item)
	}
	for _, suggestion := range suggestions {
		models = append(models, suggestion.value())
	}
	triage.value = jsv.NewObject(
		jsv.Member{Key: "version", Value: float64(1)},
		jsv.Member{Key: "checkers", Value: jskit.AnyItems(options.checkers)},
		jsv.Member{Key: "findings", Value: items},
		jsv.Member{Key: "remembered", Value: float64(triage.remembered)},
		jsv.Member{Key: "modelSuggestions", Value: models},
		jsv.Member{Key: "incompleteCheckers", Value: jskit.AnyItems(triage.incomplete)},
		jsv.Member{Key: "outcome", Value: outcomeShape()},
	)
	if skipped != 0 {
		triage.value.Set("skippedFiles", float64(skipped))
		triage.value.Set("skippedFilesByChecker", skippedByChecker)
	}
	return triage, nil
}

func formatTriage(triage *triageReport) string {
	var lines []string
	for _, item := range triage.findings {
		header := "[" + item.Str("checker") + "] " + jsString(item.Get("id")) + " " + item.Str("ruleId") + " " +
			item.Str("file") + ":" + jsString(item.Get("line"))
		if item.Get("reviewFirst") == true {
			header += " (review-first)"
		}
		lines = append(lines, header, "  "+jsString(item.Get("message")))
		checklist, _ := item.Array("checklist")
		for _, entry := range checklist {
			lines = append(lines, "  - "+jsString(entry))
		}
	}
	lines = append(lines, strconv.Itoa(len(triage.findings))+" finding(s) to verify; "+strconv.Itoa(triage.remembered)+
		" held back by earlier agent verdicts.")
	if len(triage.findings) > 0 {
		lines = append(lines, "For each, read the code and its callers, then record checker, id, status ("+
			strings.Join(statuses, ", ")+
			") and evidence in outcomes.json. Save the JSON report with `loadwise agent triage --json > triage.json` and run `"+
			recordCommand+"`.")
	}
	// Messages and file names quote scanned code, which must not reach the terminal as control characters.
	return system.TerminalSafe(strings.Join(append(lines, formatSuggestions(triage.suggestions)...), "\n"))
}

// scanEnvironment is what a check run for triage sees: the caller owns the review, and its output is read, not shown.
var scanEnvironment = map[string]string{"LOADWISE_CHECKER_GROUP": "1", "LOADWISE_AGENT": "0", "NO_COLOR": "1", "FORCE_COLOR": "0"}

func withEnvironment(values map[string]string) (restore func()) {
	var restores []func()
	for name, value := range values {
		previous, existed := os.LookupEnv(name)
		os.Setenv(name, value)
		restores = append(restores, func() {
			if existed {
				os.Setenv(name, previous)
			} else {
				os.Unsetenv(name)
			}
		})
	}
	return func() {
		for _, undo := range restores {
			undo()
		}
	}
}

// scanProject runs `loadwise check <args>` in this process and returns what it would print.
func scanProject(cwd string, args []string) (stdout, stderr string) {
	restore := withEnvironment(scanEnvironment)
	defer restore()
	argv := append([]string{"check"}, args...)
	defer func() {
		if panicked := recover(); panicked != nil {
			plan.DebugDetails(os.Getenv)
			stderr, _ = checkrun.UnexpectedFailure(fmt.Errorf("%v", panicked), argv, os.Getenv)
			stdout = ""
		}
	}()
	BeforeScan()
	result, err := checkrun.Run(checkrun.Options{Cwd: cwd, Argv: argv, PackageRoot: PackageRoot()})
	var failure *plan.Error
	switch {
	case errors.As(err, &failure):
		return "", failure.Stderr()
	case err != nil:
		stderr, _ = checkrun.UnexpectedFailure(err, argv, os.Getenv)
		return "", stderr
	case len(result.Stdout) > maxScanOutputBytes:
		return "", result.Stderr + "The Check checker printed more than " + strconv.Itoa(maxScanOutputBytes) +
			" bytes (64 MB), the most loadwise keeps. No complete report was returned. For full coverage, split the original scope by workspace or checker and verify every part. Narrowing with --workspace, --only or --min-impact alone only covers the selected subset.\n"
	}
	return result.Stdout, result.Stderr
}

// falsePositiveIDs are the ids an outcomes file marks false-positive.
func falsePositiveIDs(cwd, outcomesFile string) (map[string]bool, error) {
	parsed, err := readJSON(cwd, outcomesFile)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	object, ok := parsed.(*jsv.Object)
	if !ok {
		return ids, nil
	}
	outcomes, _ := object.Array("outcomes")
	for _, entry := range outcomes {
		if outcome, isObject := entry.(*jsv.Object); isObject && outcome.Str("status") == "false-positive" {
			if id, isText := outcome.String("id"); isText {
				ids[id] = true
			}
		}
	}
	return ids, nil
}

func runTriage(cwd string, args []string, stdout, stderr io.Writer) (int, error) {
	parsed, err := parseArgs(args, true,
		boolean("json", ""), stringOption("only"), boolean("include-review-first", ""), boolean("staged", ""),
		boolean("uncommitted", ""), stringOption("changed-since"), stringOption("outcomes"), boolean("help", "h"),
	)
	if err != nil {
		return 0, err
	}
	if parsed.Booleans["help"] {
		fmt.Fprintln(stdout, TriageUsage)
		return 0, nil
	}
	if len(parsed.Positionals) > 1 {
		return 0, failf(TriageUsage)
	}
	var only *string
	if value, given := parsed.Strings["only"]; given {
		only = &value
	}
	checkers, err := selectedCheckers(only)
	if err != nil {
		return 0, err
	}
	directory := "."
	if len(parsed.Positionals) > 0 {
		directory = parsed.Positionals[0]
	}
	scope, err := scopeArguments(parsed.Booleans["staged"], parsed.Booleans["uncommitted"], parsed.Strings)
	if err != nil {
		return 0, err
	}
	scanArgs := append([]string{"--json", "--include-contextual", "--only", strings.Join(checkers, ",")}, scope...)
	report, notes := scanProject(cwd, append(scanArgs, directory))
	notes = jskit.Trim(notes)
	if jskit.Trim(report) == "" {
		if notes == "" {
			notes = "The scanner produced no report."
		}
		return 0, failf("%s", notes)
	}
	if notes != "" {
		fmt.Fprintln(stderr, system.TerminalSafe(notes))
	}
	scanned := resolve(cwd, directory)
	findingRoots := map[string]string{}
	if slices.Contains(checkers, "maint") {
		findingRoots["maint"] = scanned
	}
	parsedReport, err := jsv.Parse(report)
	if err != nil {
		return 0, failf("The scanner returned invalid JSON for agent triage.")
	}
	options := triageOptions{
		cwd: cwd, checkers: checkers, includeReviewFirst: parsed.Booleans["include-review-first"],
		fileBase: filepath.Clean(cwd), findingRoots: findingRoots,
	}
	if outcomesFile, given := parsed.Strings["outcomes"]; given {
		if options.falsePositiveIDs, err = falsePositiveIDs(cwd, outcomesFile); err != nil {
			return 0, err
		}
	}
	triage, err := buildTriage(parsedReport, options)
	if err != nil {
		return 0, err
	}
	if parsed.Booleans["json"] {
		fmt.Fprintln(stdout, jsv.MustStringify(triage.value, 2))
	} else {
		fmt.Fprintln(stdout, formatTriage(triage))
	}
	if len(triage.incomplete) == 0 {
		return 0, nil
	}
	fmt.Fprintln(stderr, "Incomplete checkers: "+strings.Join(triage.incomplete, ", "))
	return 2, nil
}

func scopeArguments(staged, uncommitted bool, values map[string]string) ([]string, error) {
	changedSince, changed := values["changed-since"]
	chosen := 0
	for _, given := range []bool{staged, uncommitted, changed} {
		if given {
			chosen++
		}
	}
	switch {
	case chosen > 1:
		return nil, failf("Choose one of --uncommitted, --staged, or --changed-since.")
	case staged:
		return []string{"--staged"}, nil
	case uncommitted:
		return []string{"--uncommitted"}, nil
	case changed:
		return []string{"--changed-since", changedSince}, nil
	}
	return nil, nil
}
