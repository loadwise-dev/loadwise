package agentreview

// `agent verify`: whether every finding of the given reports has a documented outcome, and with --save the decisions
// that later scans replay.

import (
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const verifyUsage = "Usage: loadwise agent verify [--save] [--checker perf|rel|maint|sec|a11y] --outcomes outcomes.json report.json [more-reports.json ...]\n" +
	"Pass raw scan, fix or history JSON, or a saved check or fix report from loadwise agent pending."

const noSourceConfigReason = "no-source-config"

func checkerNamed(value jsv.Value) string {
	name, ok := value.(string)
	if !ok {
		return ""
	}
	for _, checker := range fixhistory.Checkers() {
		if name == checker.Name || name == checker.JSONKey {
			return checker.Name
		}
	}
	return ""
}

type findingIdentity struct{ checker, id string }

func (item findingIdentity) object() *jsv.Object {
	return jsv.NewObject(jsv.Member{Key: "checker", Value: item.checker}, jsv.Member{Key: "id", Value: item.id})
}

// findings keeps one object per finding in the order first recorded, as the JavaScript Map does.
type findings struct {
	order []findingIdentity
	byKey map[findingIdentity]*jsv.Object
}

func newFindings() *findings { return &findings{byKey: map[findingIdentity]*jsv.Object{}} }

func (list *findings) set(key findingIdentity, value *jsv.Object) {
	if _, known := list.byKey[key]; !known {
		list.order = append(list.order, key)
	}
	list.byKey[key] = value
}

type historyEntry struct {
	enabled bool
	value   *jsv.Object
}

type verifyLog struct {
	notApplicable, unavailable, failedApplications []any
	history                                        []historyEntry
}

type verifyState struct {
	cwd                       string
	saving                    bool
	reportDirectory, checkCwd string
	files                     map[findingIdentity]string
	// expected collects the findings the report being read asks outcomes for; historical those of history reports.
	expected, historical *findings
	log                  *verifyLog
}

func (state verifyState) addUnavailable(source, checker string) {
	state.log.unavailable = append(state.log.unavailable,
		jsv.NewObject(jsv.Member{Key: "source", Value: source}, jsv.Member{Key: "checker", Value: checker}))
}

func requireArray(value jsv.Value, label string) ([]any, error) {
	rows, ok := value.([]any)
	if !ok {
		return nil, failf("%s must be an array.", label)
	}
	return rows, nil
}

func identity(finding jsv.Value, defaultChecker string) (findingIdentity, bool) {
	object, ok := finding.(*jsv.Object)
	if !ok {
		return findingIdentity{}, false
	}
	var declared jsv.Value = defaultChecker
	if object.Has("checker") {
		declared = object.Get("checker")
	}
	checker := checkerNamed(declared)
	id, isText := object.Get("id").(string)
	if checker == "" || (defaultChecker != "" && checker != defaultChecker) || !isText || jskit.Trim(id) == "" ||
		id != jskit.Trim(id) {
		return findingIdentity{}, false
	}
	return findingIdentity{checker, id}, true
}

// isPosition reports a positive safe integer.
func isPosition(value jsv.Value) bool {
	number, ok := value.(float64)
	const maxSafeInteger = 1<<53 - 1
	return ok && number > 0 && number <= maxSafeInteger && number == math.Trunc(number)
}

func reviewLocation(finding *jsv.Object) *jsv.Object {
	location := jsv.NewObject()
	for _, key := range []string{"ruleId", "lineHash", "contextHash", "file"} {
		if text, ok := finding.String(key); ok {
			location.Set(key, text)
		}
	}
	for _, key := range []string{"line", "column"} {
		if value := finding.Get(key); isPosition(value) {
			location.Set(key, value)
		}
	}
	return location
}

func locationsConflict(previous, current *jsv.Object) bool {
	for _, field := range []string{"ruleId", "file", "line", "column"} {
		before, after := previous.Get(field), current.Get(field)
		if !jsv.IsUndefined(before) && !jsv.IsUndefined(after) && before != after {
			return true
		}
	}
	return false
}

// spread is `{ ...base, ...more }`.
func spread(base *jsv.Object, more ...*jsv.Object) *jsv.Object {
	merged := jsv.NewObject()
	for _, part := range append([]*jsv.Object{base}, more...) {
		if part == nil {
			continue
		}
		for _, member := range part.Members() {
			merged.Set(member.Key, member.Value)
		}
	}
	return merged
}

type scanContext struct {
	checker, fileBase string
	locations         map[findingIdentity]*jsv.Object
}

func newScan(checker, fileBase string) scanContext {
	return scanContext{checker, fileBase, map[findingIdentity]*jsv.Object{}}
}

// IDs hash paths relative to each scan root. Two workspaces can therefore
// produce the same ID, but a rename or an alias can also change the spelling.
// Only reject a collision when both paths still identify distinct files.
func (state verifyState) recordFile(item findingIdentity, base, file, source string) error {
	if file == "" {
		return nil
	}
	if base == "" {
		base = state.reportDirectory
		if item.checker != "maint" && state.checkCwd != "" {
			base = state.checkCwd
		}
	}
	if base == "" {
		base = state.cwd
	}
	current := resolve(base, file)
	if previous := state.files[item]; previous != "" && current != previous {
		before, err := observed.Stat(previous)
		if err == nil && before.Mode().IsRegular() {
			after, err := observed.Stat(current)
			if err == nil && after.Mode().IsRegular() && !os.SameFile(before, after) {
				return failf("%s contains conflicting files for %s finding %s: %s and %s. Verify the workspaces separately.", source, item.checker, item.id, previous, current)
			}
			return nil
		}
	}
	state.files[item] = current
	return nil
}

func recordFindings(rows jsv.Value, source string, state verifyState, scan scanContext) ([]any, error) {
	checked, err := requireArray(rows, source)
	if err != nil {
		return nil, err
	}
	for _, row := range checked {
		item, ok := identity(row, scan.checker)
		if !ok {
			return nil, failf("%s contains a finding without a valid checker and id.", source)
		}
		location := reviewLocation(row.(*jsv.Object))
		file := location.Str("file")
		if scan.fileBase != "" && file != "" && !filepath.IsAbs(file) {
			location.Set("file", relativePosix(state.cwd, resolve(scan.fileBase, file)))
		}
		previous := scan.locations[item]
		if previous != nil && locationsConflict(previous, location) {
			return nil, failf("%s contains conflicting locations for %s finding %s.", source, item.checker, item.id)
		}
		if err := state.recordFile(item, scan.fileBase, file, source); err != nil {
			return nil, err
		}
		scan.locations[item] = spread(previous, location)
		state.expected.set(item, spread(state.expected.byKey[item], item.object(), location))
	}
	return checked, nil
}

func recordFixRun(run jsv.Value, source string, state verifyState, checker string) error {
	fields, ok := run.(*jsv.Object)
	if !ok {
		fields = jsv.NewObject()
	}
	scan := newScan("", "")
	// Receipts use the checked folder for bulk and maint fixes, and the invocation
	// directory for other direct checkers. Older reports may omit that base.
	if directory := fields.Str("directory"); filepath.IsAbs(directory) {
		scan.fileBase = directory
	}
	skipped, err := hasSkippedFiles(fields, source)
	if err != nil {
		return err
	}
	if skipped {
		unavailable := checker
		if unavailable == "" {
			unavailable = "unknown"
		}
		state.addUnavailable(source, unavailable)
	}
	for _, field := range []string{"applied", "manual", "pendingReview"} {
		if _, err := recordFindings(fields.Get(field), source+"."+field, state, scan); err != nil {
			return err
		}
	}
	// Recovery receipts list intended edits separately, and history receipts predate notApplied.
	for _, field := range []string{"planned", "notApplied", "alreadyApplied"} {
		if !fields.Has(field) {
			continue
		}
		if _, err := recordFindings(fields.Get(field), source+"."+field, state, scan); err != nil {
			return err
		}
	}
	if !fields.Has("failed") {
		return nil
	}
	failed, err := recordFindings(fields.Get("failed"), source+".failed", state, scan)
	if err != nil {
		return err
	}
	for _, finding := range failed {
		failure := jsv.NewObject()
		if item, ok := identity(finding, ""); ok {
			failure = item.object()
		}
		failure.Set("source", source)
		failure.Set("reason", finding.(*jsv.Object).Get("reason"))
		state.log.failedApplications = append(state.log.failedApplications, failure)
	}
	return nil
}

var directFixKeys = []string{"applied", "alreadyApplied", "failed", "skippedFiles"}

// A direct checker --fix --only run prints IDs without checker names. The richer bulk and history formats stay strict.
func isDirectFix(report *jsv.Object) bool {
	return report.Has("alreadyApplied") && report.Has("failed") &&
		!slices.ContainsFunc(report.Keys(), func(key string) bool { return !slices.Contains(directFixKeys, key) })
}

func recordDirectFix(report *jsv.Object, source string, state verifyState, checker string) error {
	if checker == "" {
		return failf("%s needs --checker perf|rel|maint|sec|a11y for a direct checker fix.", source)
	}
	tagged := func(id jsv.Value) *jsv.Object {
		return jsv.NewObject(jsv.Member{Key: "checker", Value: checker}, jsv.Member{Key: "id", Value: id})
	}
	detailed := func(row any, field string) (any, error) {
		object, ok := row.(*jsv.Object)
		if ok && !object.Has("checker") {
			if _, isText := object.String(field); isText {
				result := tagged(object.Get("id"))
				result.Set("reason", object.Get("reason"))
				return result, nil
			}
		}
		return nil, failf("%s expects a direct fix result with an id and %s. Use --checker to label the run.", source, field)
	}
	rows := func(field string, convert func(row any) (any, error)) ([]any, error) {
		listed, err := requireArray(report.Get(field), source+"."+field)
		if err != nil {
			return nil, err
		}
		converted := make([]any, len(listed))
		for index, row := range listed {
			if converted[index], err = convert(row); err != nil {
				return nil, err
			}
		}
		return converted, nil
	}
	applied, err := rows("applied", func(row any) (any, error) { return tagged(row), nil })
	if err != nil {
		return err
	}
	alreadyApplied, err := rows("alreadyApplied", func(row any) (any, error) {
		if checker == "maint" {
			return tagged(row), nil
		}
		return detailed(row, "status")
	})
	if err != nil {
		return err
	}
	failed, err := rows("failed", func(row any) (any, error) { return detailed(row, "reason") })
	if err != nil {
		return err
	}
	skipped, err := hasSkippedFiles(report, source)
	if err != nil {
		return err
	}
	if skipped {
		state.addUnavailable(source, checker)
	}
	return recordFixRun(jsv.NewObject(
		jsv.Member{Key: "applied", Value: applied},
		jsv.Member{Key: "alreadyApplied", Value: alreadyApplied},
		jsv.Member{Key: "failed", Value: failed},
		jsv.Member{Key: "manual", Value: []any{}},
		jsv.Member{Key: "pendingReview", Value: []any{}},
	), source, state, "")
}

func recordHistory(report *jsv.Object, source string, state verifyState) error {
	enabled, isBoolean := report.Get("enabled").(bool)
	if !isBoolean {
		return failf("%s.enabled must be a boolean.", source)
	}
	runs, err := requireArray(report.Get("runs"), source+".runs")
	if err != nil {
		return err
	}
	var listed jsv.Value = []any{}
	if report.Has("reviews") {
		listed = report.Get("reviews")
	}
	reviews, err := requireArray(listed, source+".reviews")
	if err != nil {
		return err
	}
	// One-off --record-reversal runs are readable even without history opt-in. Disabled history still makes the final
	// result incomplete and prevents --save.
	oneOff := func(run any) bool {
		object, ok := run.(*jsv.Object)
		return ok && object.Str("reversalId") != ""
	}
	if !enabled && (len(reviews) > 0 || slices.ContainsFunc(runs, func(run any) bool { return !oneOff(run) })) {
		return failf("%s contains records despite history being disabled.", source)
	}
	state.log.history = append(state.log.history, historyEntry{enabled, jsv.NewObject(
		jsv.Member{Key: "source", Value: source},
		jsv.Member{Key: "enabled", Value: enabled},
		jsv.Member{Key: "runs", Value: float64(len(runs))},
		jsv.Member{Key: "reviews", Value: float64(len(reviews))},
	)})
	for index, run := range runs {
		if err := recordFixRun(run, fmt.Sprintf("%s.runs[%d]", source, index), state, ""); err != nil {
			return err
		}
	}
	// Past decisions are evidence to inspect. They do not count as current outcomes.
	_, err = recordFindings(reviews, source+".reviews", state, newScan("", ""))
	return err
}

func declaredChecker(finding any) jsv.Value {
	if object, ok := finding.(*jsv.Object); ok {
		return object.Get("checker")
	}
	return jsv.Undefined
}

// declaredCheckers is the set of checkers the findings name, "" for one that names none.
func declaredCheckers(listed []any) []string {
	var names []string
	for _, finding := range listed {
		if name := checkerNamed(declaredChecker(finding)); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func recordStandaloneScan(report *jsv.Object, source string, state verifyState, selected string) error {
	listed, err := requireArray(report.Get("findings"), source+".findings")
	if err != nil {
		return err
	}
	checker := selected
	if report.Has("checker") {
		checker = checkerNamed(report.Get("checker"))
		if checker == "" || (selected != "" && checker != selected) {
			return failf("%s declares an unknown checker or disagrees with --checker.", source)
		}
	}
	if checker == "" {
		if declared := declaredCheckers(listed); len(declared) == 0 || slices.Contains(declared, "") {
			return failf("%s needs --checker perf|rel|maint|sec|a11y for an unlabelled standalone scan.", source)
		}
	}
	skipped, err := hasSkippedFiles(report, source)
	if err != nil {
		return err
	}
	if skipped {
		names := []string{checker}
		if checker == "" {
			names = declaredCheckers(listed)
		}
		for _, name := range names {
			if name != "" {
				state.addUnavailable(source, name)
			}
		}
	}
	_, err = recordFindings(listed, source+".findings", state, newScan(checker, ""))
	return err
}

// `agent triage --json` names its checkers, so an empty finding list is still a complete review of them, and the
// checkers it could not cover are unavailable.
func triageCheckers(value jsv.Value, source string) ([]string, error) {
	listed, err := requireArray(value, source)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, name := range listed {
		checker := checkerNamed(name)
		if checker == "" {
			return nil, failf("%s names an unknown checker: %s", source, jsString(name))
		}
		names = append(names, checker)
	}
	return names, nil
}

func recordTriage(report *jsv.Object, source string, state verifyState, selected string) error {
	if report.Has("version") && report.Get("version") != float64(1) {
		return failf("%s has an unsupported triage report version. Expected version 1.", source)
	}
	checkers, err := triageCheckers(report.Get("checkers"), source+".checkers")
	if err != nil {
		return err
	}
	incomplete, err := triageCheckers(report.Get("incompleteCheckers"), source+".incompleteCheckers")
	if err != nil {
		return err
	}
	outside := func(checker string) bool { return !slices.Contains(checkers, checker) }
	if len(checkers) == 0 || slices.ContainsFunc(incomplete, outside) {
		return failf("%s has an invalid checker selection.", source)
	}
	if selected != "" && slices.ContainsFunc(checkers, func(checker string) bool { return checker != selected }) {
		return failf("%s covers checkers other than --checker %s.", source, selected)
	}
	unattributed, err := unattributedTriageSkips(report, source, incomplete)
	if err != nil {
		return err
	}
	unavailable := incomplete
	if unattributed {
		unavailable = checkers
	}
	for _, checker := range unavailable {
		state.addUnavailable(source, checker)
	}
	listed, err := recordFindings(report.Get("findings"), source+".findings", state, newScan("", ""))
	if err != nil {
		return err
	}
	if slices.ContainsFunc(listed, func(finding any) bool { return outside(checkerNamed(declaredChecker(finding))) }) {
		return failf("%s contains a finding outside its checkers.", source)
	}
	return nil
}

func unattributedTriageSkips(report *jsv.Object, source string, incomplete []string) (bool, error) {
	// Earlier reports only counted skipped files across all checkers. Never treat an unassigned skip as clean.
	skipped, err := hasSkippedFiles(report, source)
	if err != nil || !report.Has("skippedFilesByChecker") {
		return skipped, err
	}
	attribution := report.Object("skippedFilesByChecker")
	if attribution == nil {
		return false, failf("%s has invalid skipped file counts.", source)
	}
	total := 0.0
	for _, member := range attribution.Members() {
		if !slices.Contains(incomplete, member.Key) || !isPosition(member.Value) {
			return false, failf("%s has invalid skipped file counts.", source)
		}
		total += member.Value.(float64)
	}
	if report.Get("skippedFiles") != total {
		return false, failf("%s has inconsistent skipped file counts.", source)
	}
	return false, nil
}

func hasSkippedFiles(report *jsv.Object, source string) (bool, error) {
	if !report.Has("skippedFiles") {
		return false, nil
	}
	switch skipped := report.Get("skippedFiles").(type) {
	case float64:
		if skipped == 0 || isPosition(skipped) {
			return skipped > 0, nil
		}
	case []any:
		return len(skipped) > 0, nil
	}
	return false, failf("%s.skippedFiles must be a nonnegative count or an array.", source)
}

// An incomplete checker carries its failing exit code, or the reason it left source files out, with or without a report.
func isValidIncompleteCoverage(detail *jsv.Object) bool {
	if detail.Str("status") != "incomplete" {
		return false
	}
	if detail.Has("reason") {
		return detail.Str("reason") == noSourceConfigReason && !detail.Has("exitCode")
	}
	code, ok := detail.Get("exitCode").(float64)
	return ok && code == math.Trunc(code) && code >= 2
}

func notApplicableReason(checker string, detail *jsv.Object) string {
	if detail.Str("status") != "not-applicable" || detail.Has("exitCode") {
		return ""
	}
	reason := detail.Str("reason")
	if (checker == "a11y" && reason == "no-frontend-sources") || (checker == "maint" && reason == "no-supported-sources") {
		return reason
	}
	return ""
}

func combinedCoverage(report *jsv.Object, source string) (*jsv.Object, error) {
	if !report.Has("_coverage") {
		return jsv.NewObject(), nil
	}
	coverage := report.Object("_coverage")
	if coverage == nil || slices.ContainsFunc(coverage.Keys(), func(name string) bool {
		return checkerNamed(name) == "" || !report.Has(name)
	}) {
		return nil, failf("%s declares coverage for an unknown or absent checker.", source)
	}
	return coverage, nil
}

func recordCombinedScan(report *jsv.Object, source string, state verifyState, checkCwd string) error {
	coverage, err := combinedCoverage(report, source)
	if err != nil {
		return err
	}
	locations := map[findingIdentity]*jsv.Object{}
	for _, member := range report.Members() {
		name, result := member.Key, member.Value
		if name == "_coverage" {
			continue
		}
		// Unused-dismissal comments are reported alongside the checkers; they are cleanup, not findings to review.
		if name == "unusedDismissals" {
			if _, err := requireArray(result, source+".unusedDismissals"); err != nil {
				return err
			}
			continue
		}
		checker := checkerNamed(name)
		if checker == "" {
			return failf("%s has an unrecognized checker: %s", source, name)
		}
		covered := coverage.Has(name)
		if covered {
			detail := coverage.Object(name)
			if detail == nil {
				return failf("%s has invalid coverage for %s", source, name)
			}
			reason := ""
			if result == nil {
				reason = notApplicableReason(checker, detail)
			}
			if reason != "" {
				state.log.notApplicable = append(state.log.notApplicable, jsv.NewObject(
					jsv.Member{Key: "source", Value: source},
					jsv.Member{Key: "checker", Value: checker},
					jsv.Member{Key: "reason", Value: reason},
				))
				continue
			}
			if !isValidIncompleteCoverage(detail) {
				return failf("%s has invalid coverage for %s", source, name)
			}
		}
		incomplete := result == nil || covered
		section, isObject := result.(*jsv.Object)
		if !incomplete && isObject {
			if incomplete, err = hasSkippedFiles(section, source+"."+name); err != nil {
				return err
			}
		}
		if incomplete {
			state.addUnavailable(source, checker)
		}
		if result == nil {
			continue
		}
		var listed jsv.Value = jsv.Undefined
		if isObject {
			listed = section.Get("findings")
		}
		// Maintainability already reports paths relative to the checked directory. Other checkers use the caller's cwd.
		fileBase := checkCwd
		if checker == "maint" {
			fileBase = ""
		}
		if _, err := recordFindings(listed, source+"."+name+".findings", state,
			scanContext{checker, fileBase, locations}); err != nil {
			return err
		}
	}
	return nil
}

type savedReport struct {
	command, directory, checkCwd string
	report                       *jsv.Object
	failed                       bool
}

func readReport(document jsv.Value, source string, state verifyState) (savedReport, error) {
	object, ok := document.(*jsv.Object)
	if !ok {
		return savedReport{}, failf("%s must be a report object.", source)
	}
	parsed := savedReport{report: object}
	if !(object.Has("version") && object.Has("command")) &&
		!(object.Has("report") && (object.Has("version") || object.Has("command"))) {
		return parsed, nil
	}
	if object.Get("version") != float64(1) {
		return savedReport{}, failf("%s has an unsupported saved review event version. Expected version 1.", source)
	}
	directory, valid := ReviewDirectory(object)
	if !valid {
		return savedReport{}, failf("%s has an invalid saved review event. Expected a check or fix, directory and report.", source)
	}
	if state.saving {
		current, err := observed.Realpath(state.cwd)
		if err != nil {
			return savedReport{}, checkrun.FileError(err)
		}
		recorded, err := observed.Realpath(directory)
		if err != nil {
			return savedReport{}, checkrun.FileError(err)
		}
		if flavor().Relative(state.cwd, current, recorded) != "" {
			return savedReport{}, failf("%s belongs to a different directory. Run --save in the project that produced the report.", source)
		}
	}
	parsed.command = object.Str("command")
	parsed.directory = directory
	if parsed.command == "check" {
		parsed.checkCwd = object.Str("cwd")
	}
	parsed.report = object.Object("report")
	if object.Has("exitCode") {
		code := object.Get("exitCode")
		if code != float64(0) && !isPosition(code) {
			return savedReport{}, failf("%s has an invalid saved review event exit code.", source)
		}
		parsed.failed = code.(float64) >= 2
	}
	return parsed, nil
}

func recordReport(document jsv.Value, source string, state verifyState, selected string) error {
	parsed, err := readReport(document, source, state)
	if err != nil {
		return err
	}
	unavailableBefore, failuresBefore := len(state.log.unavailable), len(state.log.failedApplications)
	if err := recordContents(parsed, source, state, selected); err != nil {
		return err
	}
	// A fix can exit 2 for an individual failed edit. Its ID already requires a review outcome.
	if parsed.command == "fix" && len(state.log.failedApplications) > failuresBefore {
		return nil
	}
	// Older events may carry only an overall failure. Keep precise per-checker coverage when available.
	if !parsed.failed || len(state.log.unavailable) != unavailableBefore {
		return nil
	}
	report := parsed.report
	var names []string
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, key := range report.Keys() {
		add(checkerNamed(key))
	}
	if listed, ok := report.Array("checkers"); ok {
		for _, name := range listed {
			add(checkerNamed(name))
		}
	}
	if listed, ok := report.Array("findings"); ok {
		add(checkerNamed(report.Get("checker")))
		for _, finding := range listed {
			add(checkerNamed(declaredChecker(finding)))
		}
	}
	if len(names) == 0 {
		fallback := selected
		if fallback == "" {
			fallback = "unknown"
		}
		names = []string{fallback}
	}
	for _, name := range names {
		state.addUnavailable(source, name)
	}
	return nil
}

func recordContents(saved savedReport, source string, state verifyState, selected string) error {
	report := saved.report
	state.reportDirectory, state.checkCwd = saved.directory, saved.checkCwd
	has := func(keys ...string) bool { return slices.ContainsFunc(keys, report.Has) }
	isHistory := has("runs", "enabled")
	isFix := has("applied", "manual", "pendingReview", "notApplied")
	isScan := slices.ContainsFunc(report.Keys(), func(name string) bool { return checkerNamed(name) != "" })
	isStandalone := has("findings")
	if (saved.command == "check" && !isScan && !isStandalone) || (saved.command == "fix" && !isFix) {
		return failf("%s has a saved review report that does not match its %s command.", source, saved.command)
	}
	kinds := 0
	for _, kind := range []bool{isHistory, isFix, isScan, isStandalone} {
		if kind {
			kinds++
		}
	}
	if kinds != 1 {
		return failf("%s must contain one scan, fix or history report.", source)
	}
	if has("_coverage") && !isScan {
		return failf("%s declares coverage outside a combined scan.", source)
	}
	switch {
	// A damaged triage report must not pass as a standalone scan with its incomplete checkers ignored.
	case isStandalone && has("checkers", "incompleteCheckers", "skippedFilesByChecker"):
		return recordTriage(report, source, state, selected)
	case isStandalone:
		return recordStandaloneScan(report, source, state, selected)
	case isHistory:
		historical := state
		historical.expected = state.historical
		return recordHistory(report, source, historical)
	case isFix:
		if saved.command == "" && isDirectFix(report) {
			return recordDirectFix(report, source, state, selected)
		}
		return recordFixRun(report, source, state, selected)
	}
	checkCwd := ""
	if state.saving {
		checkCwd = saved.checkCwd
	}
	return recordCombinedScan(report, source, state, checkCwd)
}

func reviewCoverage(state verifyState, outcomes []any) (result *jsv.Object, complete bool) {
	byFinding := map[findingIdentity][]*jsv.Object{}
	var order []findingIdentity
	invalid, unexpected, missing, duplicates := []any{}, []any{}, []any{}, []any{}
	for index, outcome := range outcomes {
		item, ok := identity(outcome, "")
		if !ok {
			invalid = append(invalid, jsv.NewObject(
				jsv.Member{Key: "index", Value: float64(index)},
				jsv.Member{Key: "reason", Value: "Expected a recognized checker and a nonempty id."},
			))
			continue
		}
		object := outcome.(*jsv.Object)
		if _, seen := byFinding[item]; !seen {
			order = append(order, item)
		}
		byFinding[item] = append(byFinding[item], object)
		if state.expected.byKey[item] == nil {
			unexpected = append(unexpected, item.object())
		}
		if !isStatus(object.Get("status")) || !hasEvidence(object.Get("evidence")) {
			entry := jsv.NewObject(jsv.Member{Key: "index", Value: float64(index)})
			entry = spread(entry, item.object())
			entry.Set("reason", "Use a documented status and specific evidence.")
			invalid = append(invalid, entry)
		}
	}
	counts := map[string]int{}
	for _, item := range order {
		rows := byFinding[item]
		switch {
		case len(rows) > 1:
			duplicate := item.object()
			duplicate.Set("count", float64(len(rows)))
			duplicates = append(duplicates, duplicate)
		case state.expected.byKey[item] != nil && isStatus(rows[0].Get("status")) && hasEvidence(rows[0].Get("evidence")):
			counts[rows[0].Str("status")]++
		}
	}
	for _, item := range state.expected.order {
		if _, reviewed := byFinding[item]; !reviewed {
			missing = append(missing, state.expected.byKey[item])
		}
	}
	complete = len(state.log.unavailable)+len(missing)+len(duplicates)+len(unexpected)+len(invalid) == 0 &&
		!slices.ContainsFunc(state.log.history, func(entry historyEntry) bool { return !entry.enabled })
	countObject := jsv.NewObject()
	reviewed := 0
	for _, status := range statuses {
		countObject.Set(status, float64(counts[status]))
	}
	for count := range maps.Values(counts) {
		reviewed += count
	}
	history := []any{}
	for _, entry := range state.log.history {
		history = append(history, entry.value)
	}
	orEmpty := func(list []any) []any { return append([]any{}, list...) }
	result = jsv.NewObject(
		jsv.Member{Key: "complete", Value: complete},
		jsv.Member{Key: "expected", Value: float64(len(state.expected.order))},
		jsv.Member{Key: "reviewed", Value: float64(reviewed)},
		jsv.Member{Key: "counts", Value: countObject},
		jsv.Member{Key: "missing", Value: missing},
		jsv.Member{Key: "duplicates", Value: duplicates},
		jsv.Member{Key: "unexpected", Value: unexpected},
		jsv.Member{Key: "invalid", Value: invalid},
		jsv.Member{Key: "unavailable", Value: orEmpty(state.log.unavailable)},
	)
	if len(state.log.notApplicable) > 0 {
		result.Set("notApplicable", state.log.notApplicable)
	}
	result.Set("failedApplications", orEmpty(state.log.failedApplications))
	result.Set("history", history)
	return result, complete
}

func decisionFor(state verifyState, outcome any) (*jsv.Object, error) {
	item, ok := identity(outcome, "")
	expected := state.expected.byKey[item]
	if !ok || expected == nil {
		return nil, failf("Cannot save an outcome that matches no expected finding.")
	}
	object := outcome.(*jsv.Object)
	decision := spread(expected)
	decision.Set("status", jsString(object.Get("status")))
	decision.Set("evidence", jskit.Trim(jsString(object.Get("evidence"))))
	return decision, nil
}

// readVerdictSource is a file's real path and text, or false when it cannot be read.
func readVerdictSource(file string) (real, text string, ok bool) {
	real, err := observed.Realpath(file)
	if err != nil {
		return "", "", false
	}
	raw, err := observed.ReadFile(real)
	if err != nil {
		return "", "", false
	}
	return real, system.DecodeUTF8(raw), true
}

// savedAnchorer anchors decisions to their lines. Every context hash is read in one pass over the files, each
// decision ordered as a statement's only line, as the verdict replay reads it.
func savedAnchorer(cwd string, decisions []*jsv.Object) fixhistory.Anchorer {
	sources := &triageSources{files: map[string]*verdictSource{}, contexts: map[[3]string]string{}}
	var sites []*jsv.Object
	for _, decision := range decisions {
		if file, ok := decision.String("file"); ok {
			sites = append(sites, judgedSite(decision, resolve(cwd, file)))
		}
	}
	sources.readContexts(sites)
	return func(historyRoot string, reviewed *jsv.Object) *jsv.Object {
		line, ok := reviewed.Int("line")
		if !ok || line < 1 {
			return nil
		}
		found := sources.source(reviewed.Str("file"))
		if found == nil {
			return nil
		}
		anchor := jsv.NewObject(jsv.Member{Key: "rootFile", Value: relativePosix(historyRoot, found.real)})
		if line > len(found.lines) {
			return anchor
		}
		anchor.Set("lineHash", checkrun.HashVerdictLine(found.lines[line-1]))
		if hash := sources.contexts[siteOf(found.real, reviewed)]; hash != "" {
			anchor.Set("contextHash", hash)
		}
		return anchor
	}
}

// splitLines is text.split(/\r\n|\n|\r/).
func splitLines(text string) []string {
	return strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
}

func runVerify(cwd string, args []string, stdout, stderr io.Writer) (int, error) {
	parsed, err := parseArgs(args, true,
		stringOption("outcomes"),
		lwconfig.Option{Name: "checker", Type: "string", Multiple: true},
		boolean("save", ""), boolean("help", "h"),
	)
	if err != nil {
		return 0, err
	}
	if parsed.Booleans["help"] {
		fmt.Fprintln(stdout, verifyUsage)
		return 0, nil
	}
	outcomesFile := parsed.Strings["outcomes"]
	if outcomesFile == "" || len(parsed.Positionals) == 0 {
		return 0, failf(verifyUsage)
	}
	named, given := parsed.Multiples["checker"]
	selected := ""
	if given {
		selected = checkerNamed(named[0])
		if selected == "" || len(named) != 1 {
			return 0, failf("Pass one checker name to --checker: perf, rel, maint, sec or a11y.")
		}
	}
	document, err := readJSON(cwd, outcomesFile)
	if err != nil {
		return 0, err
	}
	var listed jsv.Value = jsv.Undefined
	if object, ok := document.(*jsv.Object); ok {
		listed = object.Get("outcomes")
	}
	outcomes, err := requireArray(listed, outcomesFile+".outcomes")
	if err != nil {
		return 0, err
	}
	saving := parsed.Booleans["save"]
	state := verifyState{
		cwd: cwd, saving: saving, files: map[findingIdentity]string{},
		expected: newFindings(), historical: newFindings(), log: &verifyLog{},
	}
	for _, report := range parsed.Positionals {
		document, err := readJSON(cwd, report)
		if err != nil {
			return 0, err
		}
		if err := recordReport(document, report, state, selected); err != nil {
			return 0, err
		}
	}
	// A stable id survives edits above a finding. Historical coordinates and hashes belong to the earlier source.
	for _, key := range state.historical.order {
		if current := state.expected.byKey[key]; current == nil || current.Str("file") == "" {
			state.expected.set(key, spread(state.historical.byKey[key], current))
		}
	}
	result, complete := reviewCoverage(state, outcomes)
	if saving && complete {
		decisions := make([]*jsv.Object, len(outcomes))
		for index, outcome := range outcomes {
			if decisions[index], err = decisionFor(state, outcome); err != nil {
				return 0, err
			}
		}
		saved, err := fixhistory.SaveReviewOutcomes(cwd, decisions, savedAnchorer(cwd, decisions), stderr)
		if err != nil {
			return 0, err
		}
		result.Set("saved", float64(saved))
	}
	fmt.Fprintln(stdout, jsv.MustStringify(result, 2))
	if complete {
		return 0, nil
	}
	return 1, nil
}
