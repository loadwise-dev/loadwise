package editorserver

// One workspace folder's scans. After a change, debounced, one `loadwise check` reports every checker; only the
// standalone scans of other languages, and a folder with a `project` setting, run one command per checker. Rapid
// changes coalesce into one scan. After a save cancels a scan, its replacement publishes even during autosave.
//
// The session's fields belong to the loop. A scan runs on its own goroutine and reaches them through do.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

const (
	debounce         = 200 * time.Millisecond
	perfSource       = "loadwise perf"
	accessibilityID  = perfSource + "-accessibility"
	performanceMarks = perfSource + "-markup"
	maintSource      = "loadwise maint"
	secSource        = "loadwise sec"

	editorScanVariable   = "LOADWISE_EDITOR_SCAN"
	sharedMarkupVariable = "LOADWISE_EDITOR_SHARED_MARKUP"
)

// The reads of the folder are variables so that a test can stall them.
var (
	selectionStampOf  = polyglotSelectionStamp
	probeFolder       = probeWorkspaceFiles
	projectCheckersOf = readProjectCheckers
)

// A replacement probe can finish around one stale OS read; further replacements wait for a slot.
const maxOutstandingWorkspaceProbes = 2

type reportKey struct{ id, source string }

// checkReports is where each checker's report from a check is kept.
var checkReports = map[string]reportKey{
	"perf":  {perfSource, perfSource},
	"rel":   {perfSource + "-reliability", perfSource},
	"maint": {maintSource, maintSource},
	"sec":   {secSource, secSource},
	"a11y":  {accessibilityID, perfSource},
}

var checkerNames = []string{"perf", "rel", "maint", "sec", "a11y"}

type checkerReport struct {
	id, source string
	findings   []*finding
}

type configProblem struct {
	file         string
	line, column int
	message      string
}

func canonicalPath(target string) string {
	if resolved, err := observed.Realpath(target); err == nil {
		return resolved
	}
	return target
}

var invalidConfig = regexp.MustCompile(`(?im)^Invalid (?:JSON in )?(.+?\.jsonc?)(?::(\d+):(\d+))?:(?:\s*)([^\r\n]*)`)

// configProblemOf reads the config file both the policy reader and the checker name. Older CLIs may omit a location.
func configProblemOf(root, reason string) *configProblem {
	match := invalidConfig.FindStringSubmatch(reason)
	if match == nil {
		return nil
	}
	name, line, column, detail := match[1], match[2], match[3], match[4]
	file, _ := insideRoot(root, name, true)
	canonicalRoot, canonicalFile := canonicalPath(root), canonicalPath(file)
	if !inside(canonicalRoot, canonicalFile) || !slices.Contains(loadwiseConfigNames, filepath.Base(canonicalFile)) {
		return nil
	}
	relative, err := filepath.Rel(canonicalRoot, canonicalFile)
	if err != nil {
		return nil
	}
	location, at, across := "", 1, 1
	if line != "" {
		location = ":" + line + ":" + column
		at, _ = strconv.Atoi(line)
		across, _ = strconv.Atoi(column)
	}
	if detail == "" {
		detail = "Invalid configuration"
	}
	return &configProblem{file: filepath.Join(root, relative), line: at, column: across, message: relative + location + ": " + detail}
}

// explicitProject uses a project setting only when it stays inside the folder and cannot be read as a flag.
func explicitProject(root, setting string) string {
	trimmed := jskit.Trim(setting)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return ""
	}
	target, _ := insideRoot(root, trimmed, true)
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return ""
	}
	return relative
}

type sessionOptions struct {
	root, name, defaultCli, engine string
	settings                       func() settings
	log, logError                  func(string)
	// onFailure reports that a scan or one of its checkers failed. coverageGap is set when the checker finished but
	// skipped input.
	onFailure func(coverageGap string, problem *configProblem)
	onSuccess func()
	// onConfigAccepted: a scan answered without reporting a config problem.
	onConfigAccepted func()
	onPolicyFiles    func([]string)
	onReports        func()
	onStatus         func()
}

type scanTask struct {
	id, source   string
	args         []string
	sharedMarkup bool
}

type workspaceProbe struct {
	includeKotlin bool
	cancel        context.CancelFunc
	done          chan struct{}
	finished      bool
	files         *folderInputs
	err           error
	created       []string
}

type scanSession struct {
	sessionOptions
	loop *loop

	disposed context.Context
	dispose_ context.CancelFunc

	reportList        []*checkerReport
	completedPolyglot map[string]string
	polyglotSelection *string
	readingSelection  bool

	revision, scannedRevision int
	running                   chan struct{}
	timer                     *time.Timer
	timerID                   int
	activeContext             context.Context
	cancelActive              context.CancelFunc
	finishNextScan            bool
	finishingReplacement      bool
	cancelObserver            context.CancelFunc
	scanning, scanFailed      bool
	configUnconfirmed         bool
	restartRequested          bool
	inputs                    *workspaceProbe
	outstandingProbes         int
	// probeSettled closes, and is replaced, each time a probe ends.
	probeSettled chan struct{}
	// readingPolicy closes when the folder's one outstanding policy read ends.
	readingPolicy chan struct{}
	// A restart refreshes the list but retains known ancestor paths for restoration.
	compilerFiles        []string
	compilerFilesCurrent bool
	savedKinds           map[string]bool
	stopRefresh          func()
}

func newScanSession(owner *loop, options sessionOptions) *scanSession {
	s := &scanSession{sessionOptions: options, loop: owner, completedPolyglot: map[string]string{}, savedKinds: map[string]bool{}, scannedRevision: -1,
		probeSettled: make(chan struct{})}
	s.disposed, s.dispose_ = context.WithCancel(context.Background())
	// Scans finished in a terminal ask the editor to refresh through the shared signal folder.
	s.stopRefresh = watch.ListenForEditorRefresh(options.root, os.Getenv, func() {
		owner.post(func() { s.schedule(scheduleOptions{filesAddedOrRemoved: true}) })
	})
	return s
}

func (s *scanSession) logLine(id, text string)   { s.log(s.name + " / " + id + " — " + text) }
func (s *scanSession) errorLine(id, text string) { s.logError(s.name + " / " + id + " — " + text) }

func (s *scanSession) logFailure(id, text, coverageGap string) {
	s.errorLine(id, text)
	s.scanFailed = true
	problem := configProblemOf(s.root, text)
	s.configUnconfirmed = s.configUnconfirmed || problem != nil
	s.onFailure(coverageGap, problem)
}

func (s *scanSession) publish() {
	s.onReports()
	s.onStatus()
}

func (s *scanSession) report(id string) *checkerReport {
	for _, report := range s.reportList {
		if report.id == id {
			return report
		}
	}
	return nil
}

// setReport keeps a report's place when it is replaced, as the order reports are read in follows their first arrival.
func (s *scanSession) setReport(made *checkerReport) {
	for index, report := range s.reportList {
		if report.id == made.id {
			s.reportList[index] = made
			return
		}
	}
	s.reportList = append(s.reportList, made)
}

func (s *scanSession) deleteReport(id string) bool {
	before := len(s.reportList)
	s.reportList = slices.DeleteFunc(s.reportList, func(report *checkerReport) bool { return report.id == id })
	return len(s.reportList) != before
}

func ruleIsPerformance(root string, reported *finding) bool {
	ruleID, _ := reported.text("ruleId")
	owner := lwconfig.PillarOfRule(ruleID)
	if owner == "" {
		owner, _ = reported.text("pillar")
	}
	if owner != "" {
		return owner == "performance"
	}
	// Across CLI versions, unstamped accessibility rules use the a11y- namespace.
	file, isText := reported.text("file")
	if strings.HasPrefix(ruleID, "a11y-") || !isText {
		return false
	}
	full, _ := insideRoot(root, file, true)
	return workspace.IsPerfMarkupFile(full)
}

func findingKeyOf(reported *finding) string {
	encoded, err := jsonMarshal([]any{reported.raw["ruleId"], reported.raw["file"], reported.raw["line"], reported.raw["column"]})
	if err != nil {
		return ""
	}
	return string(encoded)
}

// withoutListed: an older project CLI appends performance's template findings to the accessibility report too.
func withoutListed(findings, listed []*finding) []*finding {
	if len(findings) == 0 || len(listed) == 0 {
		return findings
	}
	known := map[string]bool{}
	for _, reported := range listed {
		known[findingKeyOf(reported)] = true
	}
	return slices.DeleteFunc(slices.Clone(findings), func(reported *finding) bool { return known[findingKeyOf(reported)] })
}

func (s *scanSession) keep(id, source string, findings []*finding, sharedMarkup bool) {
	if id == accessibilityID {
		var own, templates []*finding
		for _, reported := range findings {
			if ruleIsPerformance(s.root, reported) {
				templates = append(templates, reported)
			} else {
				own = append(own, reported)
			}
		}
		findings = own
		var marks []*finding
		if sharedMarkup {
			var listed []*finding
			if perf := s.report(perfSource); perf != nil {
				listed = perf.findings
			}
			marks = withoutListed(templates, listed)
		}
		if len(marks) > 0 {
			s.setReport(&checkerReport{performanceMarks, perfSource, marks})
			s.logLine(performanceMarks, strconv.Itoa(len(marks))+" finding(s)")
		} else {
			s.deleteReport(performanceMarks)
		}
	}
	s.setReport(&checkerReport{id, source, findings})
	s.logLine(id, strconv.Itoa(len(findings))+" finding(s)")
}

func (s *scanSession) removeReport(id string) bool {
	delete(s.completedPolyglot, id)
	removedMarks := id == accessibilityID && s.deleteReport(performanceMarks)
	return s.deleteReport(id) || removedMarks
}

func (s *scanSession) clear(ids ...string) {
	changed := false
	for _, id := range ids {
		if s.removeReport(id) {
			changed = true
		}
	}
	if changed {
		s.onReports()
	}
}

func (s *scanSession) clearScan() {
	clear(s.completedPolyglot)
	if len(s.reportList) == 0 {
		return
	}
	s.reportList = nil
	s.onReports()
}

func (s *scanSession) invalidateInputs() {
	if s.inputs != nil {
		s.inputs.cancel()
		s.inputs = nil
	}
}

// recordCreatedFiles: a created file can only add an input kind, so a finished probe takes it in without walking the
// tree again. A deleted file may have been the last of its kind, which only a new probe can tell.
func (s *scanSession) recordCreatedFiles(created []string) bool {
	probe := s.inputs
	if probe == nil || !probe.finished || probe.err != nil {
		return false
	}
	for _, filename := range created {
		probe.created = appendNew(probe.created, filename)
	}
	return true
}

// stale reports on the loop whether the scan of ctx has been replaced or the folder removed.
func (s *scanSession) stale(ctx context.Context) bool {
	return ctx.Err() != nil || s.disposed.Err() != nil
}

// run does task on the loop unless the scan is stale, and reports whether it ran.
func (s *scanSession) on(ctx context.Context, task func()) (ran bool) {
	s.loop.do(func() {
		if !s.stale(ctx) {
			task()
			ran = true
		}
	})
	return ran
}

func (s *scanSession) startProbe(includeKotlin bool) {
	walk, cancel := context.WithCancel(s.disposed)
	made := &workspaceProbe{includeKotlin: includeKotlin, cancel: cancel, done: make(chan struct{})}
	s.inputs = made
	s.outstandingProbes++
	probeRead := probeFolder
	go func() {
		files, err := probeRead(walk, s.root, includeKotlin)
		s.loop.post(func() {
			made.files, made.err, made.finished = files, err, true
			close(made.done)
			s.outstandingProbes--
			close(s.probeSettled)
			s.probeSettled = make(chan struct{})
		})
	}()
}

// After debouncing, validate only new paths. A directory needs a fresh walk to discover its contents.
func (probe *workspaceProbe) applyCreatedFiles(root string) bool {
	for _, filename := range probe.created {
		directories, kind := probeCreatedPath(root, filename)
		switch kind {
		case changeDirectory:
			return false
		case changeSource:
			// A single delete event for any ancestor must invalidate the cached inputs.
			for _, directory := range directories {
				probe.files.directoryKeys[fileKey(directory)] = true
			}
			probe.files.record(filepath.Dir(filename), filepath.Base(filename), probe.includeKotlin)
		}
	}
	probe.created = nil
	return true
}

func (s *scanSession) workspaceInputs(ctx context.Context, includeKotlin bool) (*folderInputs, error) {
	var probe *workspaceProbe
	for probe == nil {
		var full <-chan struct{}
		if !s.on(ctx, func() {
			if s.inputs == nil || includeKotlin && !s.inputs.includeKotlin || !s.inputs.applyCreatedFiles(s.root) {
				s.invalidateInputs()
				if s.outstandingProbes >= maxOutstandingWorkspaceProbes {
					full = s.probeSettled
					return
				}
				s.startProbe(includeKotlin)
			}
			probe = s.inputs
		}) {
			return nil, context.Canceled
		}
		if full != nil {
			select {
			case <-full:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	select {
	case <-probe.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var files *folderInputs
	var err error
	s.on(ctx, func() {
		if probe.err != nil {
			if s.inputs == probe {
				s.inputs = nil
			}
			err = probe.err
			return
		}
		copied := *probe.files
		files = &copied
	})
	if files == nil && err == nil {
		err = context.Canceled
	}
	return files, err
}

func projectTasks(project string, inputs *folderInputs, selected []string, restricted, otherCli bool) []scanTask {
	shared := otherCli && inputs.hasPerformanceMarkup && (!restricted || slices.Contains(selected, "perf") && slices.Contains(selected, "a11y"))
	return []scanTask{
		{perfSource, perfSource, []string{"perf", "-p", project}, shared},
		{checkReports["rel"].id, perfSource, []string{"rel", "-p", project}, false},
		{accessibilityID, perfSource, []string{"a11y", "-p", project}, shared},
		{maintSource, maintSource, []string{"maint", "."}, false},
		{secSource, secSource, []string{"sec", "-p", project}, false},
	}
}

// polyglotTasks: `loadwise check` does not run the standalone scans of other languages.
func polyglotTasks(inputs *folderInputs) []scanTask {
	task := func(id, source, checker string, wanted bool) scanTask {
		made := scanTask{id: id, source: source}
		if wanted {
			made.args = []string{checker, "polyglot", "."}
		}
		return made
	}
	return []scanTask{
		task(perfSource+"-polyglot", perfSource, "perf", inputs.hasPerformancePolyglot),
		// Refresh polyglot security before reliability starts its additional Kotlin work.
		task(secSource+"-polyglot", secSource, "sec", inputs.hasSecurityPolyglot),
		task(perfSource+"-polyglot-reliability", perfSource, "rel", inputs.hasReliabilityPolyglot),
	}
}

type scanRun struct {
	ctx      context.Context
	version  int
	settings settings
	// script is the CLI this scan runs, checked once before its first run.
	script  string
	checked *bool
}

func (s *scanSession) command(ctx context.Context, script string, sharedMarkup string) editorCommand {
	env := scanEnvironment(map[string]string{editorScanVariable: "1", sharedMarkupVariable: sharedMarkup})
	// The exit notice is the launcher's arrangement with this process alone.
	delete(env, "LOADWISE_EXIT_NOTICE")
	return editorCommand{cli: script, defaultCli: s.defaultCli, engine: s.engine, root: s.root, env: env}
}

// chosenScript falls back when the CLI the client found in the project is gone; a path the user set is never replaced.
func (s *scanSession) chosenScript(current settings) string {
	if current.cli == "" {
		return s.defaultCli
	}
	if !current.cliFromProject {
		return current.cli
	}
	info, err := observed.Stat(current.cli)
	if err == nil && info.Mode().IsRegular() {
		return current.cli
	}
	reason := "no longer exists"
	if err == nil {
		reason = "is no longer a regular file"
	}
	s.log(s.name + " — The project CLI " + current.cli + " " + reason + ". Using the bundled checkers.")
	return s.defaultCli
}

func (s *scanSession) requireScript(script string) error {
	if !filepath.IsAbs(script) {
		return errors.New("The loadwise.cli setting must be an absolute path.")
	}
	// The server's own checkers run in the engine, which is there.
	if script == s.defaultCli {
		return nil
	}
	info, err := observed.Stat(script)
	if err != nil {
		return errors.New("The loadwise.cli setting names a file that does not exist: " + script)
	}
	if !info.Mode().IsRegular() {
		return errors.New("The loadwise.cli setting must name a regular file such as dist/bin/loadwise.js: " + script)
	}
	return nil
}

func (s *scanSession) runTask(ctx context.Context, task scanTask, script string) (bool, error) {
	if task.args == nil {
		s.on(ctx, func() { s.clear(task.id) })
		return false, nil
	}
	polyglot := task.args[1] == "polyglot"
	done := false
	s.on(ctx, func() { done = polyglot && s.completedPolyglot[task.id] == script })
	if done {
		return false, nil
	}
	shared := "0"
	if task.sharedMarkup {
		shared = "1"
	}
	findings, note, err := readFindings(ctx, s.command(ctx, script, shared), task.args)
	if err != nil {
		return false, err
	}
	refreshed := false
	s.on(ctx, func() {
		if note != "" {
			s.logFailure(task.id, note, note)
		}
		s.keep(task.id, task.source, findings, task.sharedMarkup)
		s.publish()
		refreshed = polyglot && note == ""
	})
	return refreshed, nil
}

func (s *scanSession) readSelection(ctx context.Context) (selectionStamp, bool) {
	// An OS read can outlive its deadline. Limit each folder to one outstanding probe.
	busy := false
	if !s.on(ctx, func() {
		busy = s.readingSelection
		s.readingSelection = true
	}) || busy {
		return selectionStamp{}, false
	}
	release := func() { s.readingSelection = false }
	if ctx.Err() != nil {
		s.loop.post(release)
		return selectionStamp{}, false
	}
	deadline, cancel := context.WithTimeout(ctx, selectionTimeoutMs*time.Millisecond)
	defer cancel()
	type answer struct {
		stamp selectionStamp
		ok    bool
	}
	read := make(chan answer, 1)
	go func() {
		stamp, ok := selectionStampOf(deadline, s.root)
		s.loop.post(release)
		read <- answer{stamp, ok}
	}()
	select {
	case found := <-read:
		return found.stamp, found.ok
	case <-deadline.Done():
		return selectionStamp{}, false
	}
}

func (s *scanSession) runScanTasks(run *scanRun, tasks []scanTask, selected []string, restricted bool) {
	ctx := run.ctx
	checkedSelection := false
	var before selectionStamp
	hasBefore := false
	var refreshed []string
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		if task.args != nil && restricted && !slices.Contains(selected, task.args[0]) {
			s.on(ctx, func() { s.clear(task.id) })
			continue
		}
		if !checkedSelection && task.args != nil && task.args[1] == "polyglot" {
			checkedSelection = true
			// Forget completed polyglot runs when the selection changed since they were recorded.
			before, hasBefore = s.readSelection(ctx)
			if !s.on(ctx, func() {
				if !hasBefore || s.polyglotSelection == nil || before.content != *s.polyglotSelection {
					clear(s.completedPolyglot)
					s.polyglotSelection = nil
				}
			}) {
				return
			}
		}
		var err error
		if task.args != nil {
			err = s.requireScript(run.script)
		}
		done := false
		if err == nil && ctx.Err() == nil {
			done, err = s.runTask(ctx, task, run.script)
		}
		if ctx.Err() != nil {
			return
		}
		if done {
			refreshed = append(refreshed, task.id)
		}
		if err != nil {
			s.on(ctx, func() {
				message := err.Error()
				s.configUnconfirmed = true
				if configProblemOf(s.root, message) == nil {
					s.clear(task.id)
				}
				s.logFailure(task.id, message, "")
			})
		}
	}
	if !hasBefore || len(refreshed) == 0 || ctx.Err() != nil {
		return
	}
	after, ok := s.readSelection(ctx)
	s.on(ctx, func() {
		if !ok || after != before {
			clear(s.completedPolyglot)
			s.polyglotSelection = nil
			return
		}
		s.polyglotSelection = &after.content
		for _, id := range refreshed {
			s.completedPolyglot[id] = run.script
		}
	})
}

// runCheckScan: one run answers for every checker; its reports are published together.
func (s *scanSession) runCheckScan(run *scanRun, inputs *folderInputs, selected []string, restricted bool) {
	ctx := run.ctx
	// An empty folder has nothing to check, and maintainability fails a folder without a single source file.
	var checkers []string
	var inactive []string
	for _, checker := range checkerNames {
		if inputs.hasFiles && (!restricted || slices.Contains(selected, checker)) && (checker != "maint" || inputs.hasSource) {
			checkers = append(checkers, checker)
		} else {
			inactive = append(inactive, checkReports[checker].id)
		}
	}
	s.on(ctx, func() { s.clear(inactive...) })
	if len(checkers) == 0 {
		return
	}
	var outcomes []checkerOutcome
	var notes string
	legacy := false
	err := s.requireScript(run.script)
	if err == nil && ctx.Err() == nil {
		outcomes, notes, legacy, err = runFolderCheck(ctx, s.command(ctx, run.script, "0"), checkers)
	}
	s.on(ctx, func() {
		if err != nil {
			message := err.Error()
			s.configUnconfirmed = true
			if configProblemOf(s.root, message) == nil {
				for _, checker := range checkers {
					s.clear(checkReports[checker].id)
				}
			}
			s.logFailure("loadwise check", message, "")
			return
		}
		for _, outcome := range outcomes {
			key := checkReports[outcome.checker]
			if outcome.reported {
				s.keep(key.id, key.source, outcome.findings, slices.Contains(checkers, "perf"))
			} else {
				s.removeReport(key.id)
			}
		}
		s.publish()
		incomplete, covered := false, true
		for _, outcome := range outcomes {
			if !legacy && (!outcome.incomplete || outcome.missingSourceConfig && !inputs.hasScript) {
				continue
			}
			incomplete = true
			covered = covered && (outcome.reported || outcome.missingSourceConfig)
		}
		if !incomplete {
			return
		}
		note := notes
		if note == "" {
			note = "The checker reported incomplete coverage."
		}
		gap := ""
		if covered {
			gap = note
		}
		s.logFailure("loadwise check", note, gap)
	})
}

// projectCheckers reads the policy off the scan's goroutine, so that a cancelled scan does not wait for an OS read.
// The folder has one read outstanding at most, and its result is never used for a newer scan.
func (s *scanSession) projectCheckers(ctx context.Context) ([]string, error) {
	var mine chan struct{}
	var compilerFiles []string
	var refreshCompiler bool
	var project string
	for mine == nil {
		var busy <-chan struct{}
		if !s.on(ctx, func() {
			if s.readingPolicy != nil {
				busy = s.readingPolicy
				return
			}
			mine = make(chan struct{})
			s.readingPolicy = mine
			compilerFiles = s.compilerFiles
			refreshCompiler = !s.compilerFilesCurrent
			if refreshCompiler {
				project = explicitProject(s.root, s.settings().project)
			}
		}) {
			return nil, context.Canceled
		}
		if busy != nil {
			select {
			case <-busy:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	type selection struct {
		checkers []string
		err      error
	}
	answered := make(chan selection, 1)
	read, done := projectCheckersOf, mine
	go func() {
		checkers, err := read(ctx, s.root, func(files []string) {
			if refreshCompiler && ctx.Err() == nil {
				compilerFiles = watch.EditorCompilerDependencies(s.root, project, compilerFiles)
			}
			s.on(ctx, func() {
				s.compilerFiles = compilerFiles
				s.compilerFilesCurrent = true
				s.onPolicyFiles(slices.Concat(files, compilerFiles))
			})
		})
		s.loop.post(func() {
			s.readingPolicy = nil
			close(done)
		})
		answered <- selection{checkers, err}
	}()
	select {
	case found := <-answered:
		return found.checkers, found.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *scanSession) observePolicy() {
	if s.cancelObserver != nil {
		s.cancelObserver()
	}
	// Default scans keep their original checker selection and never wait for policy discovery.
	ctx, cancel := context.WithCancel(s.disposed)
	s.cancelObserver = cancel
	go func() {
		if _, err := s.projectCheckers(ctx); err != nil {
			s.on(ctx, func() {
				cancel()
				s.cancelObserver = nil
				s.errorLine("project policy", err.Error())
			})
		}
	}()
}

func (s *scanSession) scan(ctx context.Context, version int) error {
	run := &scanRun{ctx: ctx, version: version}
	enabled := false
	if !s.on(ctx, func() {
		restart := s.restartRequested
		s.restartRequested = false
		run.settings = s.settings()
		if !run.settings.enabled {
			s.onPolicyFiles(nil)
			s.clearScan()
			return
		}
		enabled = true
		if !run.settings.useProjectCheckers && (restart || s.cancelObserver == nil) {
			s.observePolicy()
		}
	}) || !enabled {
		return nil
	}
	var selected []string
	restricted := false
	if run.settings.useProjectCheckers {
		found, err := s.projectCheckers(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if configProblemOf(s.root, err.Error()) == nil {
				s.on(ctx, s.clearScan)
			}
			return err
		}
		selected, restricted = found, found != nil
	}
	files, err := s.workspaceInputs(ctx, !restricted || slices.Contains(selected, "rel"))
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	proceed := false
	project := ""
	s.on(ctx, func() {
		if version != s.revision && !s.finishingReplacement {
			return
		}
		proceed = true
		run.script = s.chosenScript(run.settings)
		project = explicitProject(s.root, run.settings.project)
	})
	if !proceed {
		return nil
	}
	if project == "" {
		s.runCheckScan(run, files, selected, restricted)
		s.runScanTasks(run, polyglotTasks(files), selected, restricted)
		return nil
	}
	otherCli := !samePathName(run.script, s.defaultCli)
	tasks := projectTasks(project, files, selected, restricted, otherCli)
	if !slices.ContainsFunc(tasks, func(task scanTask) bool { return task.sharedMarkup }) {
		s.on(ctx, func() { s.clear(performanceMarks) })
	}
	if otherCli {
		s.runScanTasks(run, append(tasks, polyglotTasks(files)...), selected, restricted)
		return nil
	}
	for _, task := range tasks {
		s.runScanTasks(run, []scanTask{task}, selected, restricted)
	}
	s.runScanTasks(run, polyglotTasks(files), selected, restricted)
	return nil
}

func (s *scanSession) runScan() {
	var ctx context.Context
	version := 0
	s.loop.do(func() {
		if s.disposed.Err() != nil || s.revision == s.scannedRevision {
			return
		}
		version = s.revision
		s.scannedRevision = version
		s.activeContext, s.cancelActive = context.WithCancel(s.disposed)
		ctx = s.activeContext
		// A replacement protects its own discovery from the next save.
		s.finishingReplacement = s.finishNextScan && (s.inputs == nil || s.inputs.finished)
		s.finishNextScan = false
		s.scanning, s.scanFailed, s.configUnconfirmed = true, false, false
		s.onStatus()
	})
	if ctx == nil {
		return
	}
	err := s.scan(ctx, version)
	s.loop.do(func() {
		switch {
		case err != nil:
			if s.disposed.Err() == nil && version == s.revision {
				s.logError(s.name + " — " + err.Error())
				s.onFailure("", configProblemOf(s.root, err.Error()))
			}
		case !s.stale(ctx):
			if !s.configUnconfirmed {
				s.onConfigAccepted()
			}
			if !s.scanFailed {
				s.onSuccess()
			}
		}
		s.cancelActive()
		s.activeContext, s.cancelActive = nil, nil
		s.finishingReplacement, s.scanning = false, false
		s.onStatus()
	})
}

func (s *scanSession) stopTimer() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerID++
}

// start runs a scan after the one before it. It is called on the loop; done, when set, is told whether ready allowed it.
func (s *scanSession) start(ready func() bool, done chan<- bool) {
	s.stopTimer()
	previous, current := s.running, make(chan struct{})
	s.running = current
	go func() {
		if previous != nil {
			<-previous
		}
		// After the cancelled scan winds down, a newer settings request may still be pending.
		allowed := true
		if ready != nil {
			s.loop.do(func() { allowed = ready() })
		}
		if allowed {
			s.runScan()
		}
		s.loop.post(func() {
			if s.running == current {
				s.running = nil
			}
		})
		close(current)
		if done != nil {
			done <- allowed
		}
	}()
}

// firstSaveOfKind: a client without file watching may send only a save when a new input kind appears.
func (s *scanSession) firstSaveOfKind(filename string) bool {
	if filename == "" {
		return false
	}
	suffix := extensionOf(filename)
	// A page.html save does not establish that performance markup such as index.html exists.
	kind := "infrastructure"
	if slices.Contains(sourceSuffixes, suffix) {
		kind = suffix
	} else if workspace.IsMarkupFile(filename) {
		kind = "markup"
		if workspace.IsPerfMarkupFile(filename) {
			kind = "performance-markup"
		}
	}
	if s.savedKinds[kind] {
		return false
	}
	s.savedKinds[kind] = true
	return true
}

type scheduleOptions struct {
	restart, filesAddedOrRemoved bool
	// createdFiles is set only when every added or removed file was created.
	createdFiles    []string
	hasCreatedFiles bool
	savedSource     string
	sourceEditsOnly bool
}

func (s *scanSession) schedule(options scheduleOptions) {
	if s.disposed.Err() != nil {
		return
	}
	restart, filesChanged := options.restart, options.filesAddedOrRemoved
	if restart || filesChanged || !options.sourceEditsOnly {
		clear(s.completedPolyglot)
	}
	s.restartRequested = s.restartRequested || restart
	if restart {
		s.compilerFilesCurrent = false
	}
	if restart || filesChanged {
		clear(s.savedKinds)
	}
	newInputKind := s.firstSaveOfKind(options.savedSource)
	invalidatesPendingRead := newInputKind && s.inputs != nil && !s.inputs.finished
	if restart || filesChanged || newInputKind {
		recorded := !restart && filesChanged && options.hasCreatedFiles && s.recordCreatedFiles(options.createdFiles)
		if !recorded {
			s.invalidateInputs()
		}
	}
	s.revision++
	// Faster saves than the debounce interval must not keep pushing back a cancelled scan's replacement.
	if !restart && !filesChanged && s.finishNextScan && s.timer != nil {
		return
	}
	s.stopTimer()
	active := s.cancelActive != nil && s.activeContext.Err() == nil
	if restart || filesChanged {
		s.finishNextScan = false
		if s.cancelActive != nil {
			s.cancelActive()
		}
	} else if active && (!s.finishingReplacement || invalidatesPendingRead) {
		s.finishNextScan = true
		s.cancelActive()
	}
	if restart && s.cancelObserver != nil {
		s.cancelObserver()
		s.cancelObserver = nil
	}
	id := s.timerID
	s.timer = time.AfterFunc(debounce, func() {
		s.loop.post(func() {
			if id == s.timerID {
				s.start(nil, nil)
			}
		})
	})
}

// scanNow scans without waiting for the debounce; the channel says whether ready allowed it.
func (s *scanSession) scanNow(ready func() bool) <-chan bool {
	s.schedule(scheduleOptions{restart: true})
	done := make(chan bool, 1)
	s.start(ready, done)
	return done
}

func (s *scanSession) isScanning() bool { return s.scanning }

func (s *scanSession) hasInputDirectory(filename string) bool {
	probe := s.inputs
	return probe != nil && probe.finished && probe.err == nil && probe.files.directoryKeys[fileKey(filename)]
}

// dispose ends the session; the channel closes when its scan has ended, and is nil when none runs.
func (s *scanSession) dispose() <-chan struct{} {
	s.stopTimer()
	s.dispose_()
	s.invalidateInputs()
	if s.stopRefresh != nil {
		// The listener may be asking for a scan, so it is not waited for on the loop.
		go s.stopRefresh()
		s.stopRefresh = nil
	}
	return s.running
}
