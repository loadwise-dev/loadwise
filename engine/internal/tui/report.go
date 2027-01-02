package tui

// report.ts: the findings of a `check --json` report.

import (
	"errors"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const (
	levelError   = "error"
	levelWarning = "warning"
	levelNote    = "note"

	safetySafe   = "safe"
	safetyUnsafe = "unsafe"
	safetyNone   = "none"
)

// Finding is TuiFinding. Line and Column are nil when the report names none.
type Finding struct {
	Pillar, CheckerShort, RuleID, ID, Level, Impact, File  string
	Line, Column                                           *float64
	Location, AbsPath, Message, FixDiff, FixSafety, Recipe string
	Fixable, Fixed                                         bool
	haystack                                               string
	// together is the edit a bulk apply writes for this finding and those that share its statement.
	together *together
	// raw is the finding as the scan reported it, which is what a fix applies.
	raw *jsv.Object
}

// Report is TuiParsedReport.
type Report struct {
	Findings      []*Finding
	Coverage      []string
	Ran, Selected int
}

type checker struct{ short, pillar string }

// checkers is reportNames of checker-names.ts, in report order.
var checkers = []checker{{"perf", "performance"}, {"rel", "reliability"}, {"maint", "maintainability"},
	{"sec", "security"}, {"a11y", "accessibility"}}

func severityRank(level string) int {
	switch level {
	case levelError:
		return 0
	case levelWarning:
		return 1
	}
	return 2
}

// recipePreview is recipe-preview.ts: reports can come from a project CLI, so only built-in recipes get a command.
func recipePreview(name string) string {
	if name == "verified-private-types" {
		return "npx loadwise fix --all --recipe verified-private-types --dry-run"
	}
	return ""
}

func isString(value jsv.Value) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

func object(value jsv.Value) (*jsv.Object, bool) {
	record, ok := value.(*jsv.Object)
	return record, ok && record != nil
}

func isSafeInteger(number float64) bool {
	return number == math.Trunc(number) && math.Abs(number) <= 1<<53-1
}

func validFixChange(value jsv.Value) bool {
	change, ok := object(value)
	if !ok {
		return false
	}
	_, before := isString(change.Get("before"))
	_, after := isString(change.Get("after"))
	file, hasFile := isString(change.Get("file"))
	line, hasLine := change.Get("line").(float64)
	return before && after && hasFile && jskit.Trim(file) != "" && hasLine && isSafeInteger(line) && line >= 1
}

// parsedFix is parseFix: nil for a fix that is not well formed.
func parsedFix(value jsv.Value) (fix *jsv.Object, changes int) {
	record, ok := object(value)
	if !ok {
		return nil, 0
	}
	for _, name := range []string{"requiresReview", "requiresExplicitSelection"} {
		if flag := record.Get(name); !jsv.IsUndefined(flag) {
			if _, isBool := flag.(bool); !isBool {
				return nil, 0
			}
		}
	}
	if list, ok := record.Array("changes"); ok {
		for _, change := range list {
			if !validFixChange(change) {
				return nil, 0
			}
		}
		changes = len(list)
	}
	return record, changes
}

func formatNumber(number float64) string {
	if isSafeInteger(number) {
		return strconv.FormatInt(int64(number), 10)
	}
	text, _ := jsv.Stringify(number, 0)
	return text
}

func optionalNumber(value jsv.Value) *float64 {
	if number, ok := value.(float64); ok {
		return &number
	}
	return nil
}

func stringField(record *jsv.Object, name string) string {
	text, _ := isString(record.Get(name))
	return text
}

func parseFinding(raw *jsv.Object, finding *Finding) {
	switch id := raw.Get("id").(type) {
	case string:
		finding.ID = id
	case float64:
		finding.ID = formatNumber(id)
	}
	finding.Line, finding.Column = optionalNumber(raw.Get("line")), optionalNumber(raw.Get("column"))
	finding.Location = "Project"
	if finding.File != "" {
		parts := []string{finding.File}
		for _, number := range []*float64{finding.Line, finding.Column} {
			if number != nil {
				parts = append(parts, formatNumber(*number))
			}
		}
		finding.Location = strings.Join(parts, ":")
	}
	finding.Message = stringField(raw, "message")
	finding.Impact = stringField(raw, "impactLevel")
	fix, changes := parsedFix(raw.Get("fix"))
	level := raw.Get("level")
	finding.Level = formats.FindingLevel(finding.Pillar, jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: finding.RuleID}, jsv.Member{Key: "level", Value: level},
		jsv.Member{Key: "contextualReason", Value: stringField(raw, "contextualReason")}))
	finding.FixSafety = safetyNone
	if fix != nil {
		finding.FixDiff = formats.FormatFixDiff(fix)
		if fixable, ok := raw.Get("fixable").(bool); (!ok || fixable) && finding.ID != "" && changes > 0 {
			// Bulk mode must not infer safety from an older report's fixable flag.
			review, _ := fix.Bool("requiresReview")
			explicit, _ := fix.Bool("requiresExplicitSelection")
			finding.FixSafety = safetyUnsafe
			if stringField(fix, "safety") == safetySafe && !review && !explicit {
				finding.FixSafety = safetySafe
			}
		}
	}
	finding.Fixable = finding.FixSafety != safetyNone
	if recipe := stringField(raw, "suggestedRecipe"); !finding.Fixable && recipePreview(recipe) != "" {
		finding.Recipe = recipe
	}
	finding.haystack = jskit.ToLowerCase(finding.Pillar + " " + finding.CheckerShort + " " + finding.RuleID + " #" +
		finding.ID + " " + finding.Location + " " + finding.Message + " " + finding.Impact + " " + finding.Recipe)
}

func nodePath() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

func exists(file string) bool {
	// Node asks Windows for the long form of a path, which keeps a trailing space or dot.
	if runtime.GOOS == "windows" && len(file) > 2 && file[1] == ':' {
		file = `\\?\` + file
	}
	_, err := observed.Stat(file)
	return err == nil
}

func resolveFindingPath(projectDir, file, cwd string) string {
	paths := nodePath()
	if file == "" {
		return ""
	}
	if paths.IsAbsolute(file) {
		return paths.Normalize(file)
	}
	fromProject := paths.Resolve(cwd, projectDir, file)
	if projectDir == cwd {
		return fromProject
	}
	fromCwd := paths.Resolve(cwd, file)
	if fromProject == fromCwd || exists(fromProject) {
		return fromProject
	}
	if exists(fromCwd) {
		return fromCwd
	}
	return fromProject
}

func coverageNotes(report *jsv.Object) (incomplete, notApplicable []string, err error) {
	value := report.Get("_coverage")
	if jsv.IsUndefined(value) {
		return nil, nil, nil
	}
	coverage, ok := object(value)
	if !ok {
		return nil, nil, errors.New("invalid checker coverage")
	}
	for _, member := range coverage.Members() {
		entry, ok := object(member.Value)
		if !ok {
			return nil, nil, errors.New("invalid coverage entry")
		}
		status := stringField(entry, "status")
		note := member.Key + " " + status
		if reason := stringField(entry, "reason"); reason != "" {
			note += ": " + reason
		}
		if code, ok := entry.Get("exitCode").(float64); ok {
			note += " (exit " + formatNumber(code) + ")"
		}
		switch status {
		case "incomplete":
			incomplete = append(incomplete, note)
		case "not-applicable":
			notApplicable = append(notApplicable, note)
		default:
			return nil, nil, errors.New("invalid coverage status")
		}
	}
	return incomplete, notApplicable, nil
}

func reportedSkipCount(value jsv.Value) (int, bool) {
	if jsv.IsUndefined(value) {
		return 0, true
	}
	switch skipped := value.(type) {
	case []any:
		return len(skipped), true
	case float64:
		if isSafeInteger(skipped) && skipped >= 0 {
			return int(skipped), true
		}
	}
	return 0, false
}

// checkerFindings is nil, without an error, for a checker that reported nothing.
func checkerFindings(report *jsv.Object, pillar string, coverage *[]string) (rows []any, ran bool, err error) {
	covered, ok := object(report.Get("_coverage"))
	hasCoverage := ok && covered.Has(pillar)
	value := report.Get(pillar)
	if value == nil {
		if !hasCoverage {
			*coverage = append(*coverage, pillar+" incomplete: no report")
		}
		return nil, false, nil
	}
	section, ok := object(value)
	if !ok {
		return nil, false, errors.New("invalid report")
	}
	rows, ok = section.Array("findings")
	if !ok {
		return nil, false, errors.New("invalid report")
	}
	skipped, ok := reportedSkipCount(section.Get("skippedFiles"))
	if !ok {
		return nil, false, errors.New("invalid skipped files")
	}
	if skipped != 0 && !hasCoverage {
		plural := "s"
		if skipped == 1 {
			plural = ""
		}
		*coverage = append(*coverage, pillar+" skipped "+strconv.Itoa(skipped)+" file"+plural)
	}
	return rows, true, nil
}

// ParseReport is parseCheckJsonToTuiFindings.
func ParseReport(rawJSON, projectDir, cwd string) (*Report, error) {
	value, err := jsv.Parse(rawJSON)
	if err != nil {
		return nil, err
	}
	parsed, ok := object(value)
	if !ok {
		return nil, errors.New("expected a Loadwise check report")
	}
	incomplete, notApplicable, err := coverageNotes(parsed)
	if err != nil {
		return nil, err
	}
	report := &Report{Findings: []*Finding{}, Coverage: incomplete}
	filePaths := map[string]string{}
	projectRoot := nodePath().Resolve(cwd, filepath.FromSlash(projectDir))
	for _, checker := range checkers {
		if !parsed.Has(checker.pillar) {
			continue
		}
		report.Selected++
		rows, ran, err := checkerFindings(parsed, checker.pillar, &report.Coverage)
		if err != nil {
			return nil, err
		}
		if !ran {
			continue
		}
		report.Ran++
		for _, row := range rows {
			raw, ok := object(row)
			if !ok || jskit.Trim(stringField(raw, "ruleId")) == "" {
				return nil, errors.New("invalid finding: expected a non-empty ruleId")
			}
			file := stringField(raw, "file")
			absolute, known := filePaths[file]
			if !known {
				absolute = resolveFindingPath(projectRoot, file, cwd)
				filePaths[file] = absolute
			}
			finding := &Finding{RuleID: stringField(raw, "ruleId"), Pillar: checker.pillar,
				CheckerShort: checker.short, File: file, AbsPath: absolute, raw: raw}
			parseFinding(raw, finding)
			report.Findings = append(report.Findings, finding)
		}
	}
	if report.Selected == 0 {
		return nil, errors.New("no checker reports found")
	}
	// The status bar shows only the first note. Show coverage gaps before checkers that do not apply.
	report.Coverage = append(report.Coverage, notApplicable...)
	slices.SortStableFunc(report.Findings, compareFindings)
	return report, nil
}

func numberOrZero(number *float64) float64 {
	if number == nil {
		return 0
	}
	return *number
}

func compareStrings(left, right string) int {
	if left == right {
		return 0
	}
	return jskit.LocaleCompare(left, right)
}

func compareNumbers(left, right float64) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	}
	return 0
}

func compareFindings(left, right *Finding) int {
	if order := severityRank(left.Level) - severityRank(right.Level); order != 0 {
		return order
	}
	if order := compareStrings(left.Pillar, right.Pillar); order != 0 {
		return order
	}
	if order := compareStrings(left.File, right.File); order != 0 {
		return order
	}
	if order := compareNumbers(numberOrZero(left.Line), numberOrZero(right.Line)); order != 0 {
		return order
	}
	if order := compareNumbers(numberOrZero(left.Column), numberOrZero(right.Column)); order != 0 {
		return order
	}
	if order := compareStrings(left.RuleID, right.RuleID); order != 0 {
		return order
	}
	return compareStrings(left.ID, right.ID)
}
