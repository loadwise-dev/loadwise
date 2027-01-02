package text

import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Terminal output stays scannable; the full example is always in the JSON report.
const maxFixLines = 8

// FindingLabel is findingLabel: `[rule #id]`, or `[rule]` for a finding without an id.
func FindingLabel(finding *jsv.Object) string {
	ruleID := jsString(finding.Get("ruleId"))
	if id := finding.Get("id"); jsv.Truthy(id) {
		return "[" + ruleID + " #" + jsString(id) + "]"
	}
	return "[" + ruleID + "]"
}

func exampleLines(code string) []string {
	lines := strings.Split(code, "\n")
	if len(lines) > maxFixLines {
		lines = append(lines[:maxFixLines-1:maxFixLines-1], "...")
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, "  Example (generic, adapt it to this code):")
	for _, line := range lines {
		out = append(out, "    "+line)
	}
	return out
}

// needsExample: a finding without a fix shows its generic example, unless its message already spells out the change.
func needsExample(finding *jsv.Object) bool {
	return !truthy(finding, "fix") && truthy(finding, "example") && !truthy(finding, "suggestion")
}

var hotPathLabels = map[string]string{
	"request":    "request path",
	"background": "background job",
	"script":     "script or migration",
	"test":       "test",
}

// hotPathLabel is hotPathLabel: the rank's label, or "" for an unknown rank or no hot path.
func hotPathLabel(finding *jsv.Object) string {
	hotPath := finding.Get("hotPath")
	if !jsv.Truthy(hotPath) {
		return ""
	}
	rank, ok := field(objectOf(hotPath), "rank").(string)
	if !ok {
		return ""
	}
	return hotPathLabels[rank]
}

// FormatImpact is formatImpact: the before -> after line of an impact estimate, or "" for none and for a
// millisecond estimate with nothing measured behind it.
func FormatImpact(impact jsv.Value) string {
	if !jsv.Truthy(impact) {
		return ""
	}
	object := objectOf(impact)
	measured, _ := field(object, "measured").([]any)
	if field(object, "unit") == "ms" && field(object, "kind") != "measured" && len(measured) == 0 {
		return ""
	}
	method := jsString(field(object, "method"))
	method = strings.TrimSuffix(method, ".")
	return "Impact: " + impactSide(object, "before") + " -> " + impactSide(object, "after") + "; method: " + method + "."
}

func impactSide(impact *jsv.Object, side string) string {
	isMeasured := field(impact, "kind") == "measured"
	if list, ok := field(impact, "measured").([]any); ok && !isMeasured {
		for _, item := range list {
			if item == side {
				isMeasured = true
				break
			}
		}
	}
	value := field(impact, side)
	approximate := ""
	if _, isNumber := value.(float64); isNumber && !isMeasured {
		approximate = "~"
	}
	kind := "estimated"
	if isMeasured {
		kind = "measured"
	}
	return approximate + impactAmount(value, jsString(field(impact, "unit"))) + " " + kind
}

func impactAmount(value jsv.Value, unit string) string {
	number, isNumber := value.(float64)
	if !isNumber {
		return jsString(value) + " " + unit
	}
	if unit == "ms" && number >= 1000 {
		return impactNumber(number/1000) + " s"
	}
	if number == 1 && strings.HasSuffix(unit, "s") && unit != "ms" {
		unit = jskit.Slice(unit, 0, jskit.Length(unit)-1)
	}
	return impactNumber(number) + " " + unit
}

func impactNumber(value float64) string {
	digits := 0
	if math.Abs(value) < 10 {
		digits = 1
	}
	return jskit.ToLocaleStringMax(value, digits)
}

// findingDetailLines is findingDetailLines: impact, hot path, confirmation, then the fix or the generic example.
func findingDetailLines(finding *jsv.Object, withExample bool) []string {
	var lines []string
	if impact := FormatImpact(finding.Get("impact")); impact != "" {
		lines = append(lines, "  "+impact)
	}
	if label := hotPathLabel(finding); label != "" {
		lines = append(lines, "  Hot path: "+label+" ("+jsString(field(objectOf(finding.Get("hotPath")), "reason"))+")")
	}
	if finding.Get("confidence") == "confirmed" && truthy(finding, "confidenceReason") && !truthy(finding, "contextualReason") {
		lines = append(lines, "  Confirmed: "+jsString(finding.Get("confidenceReason")))
	}
	if fix := finding.Get("fix"); jsv.Truthy(fix) {
		lines = append(lines, fixLines(objectOf(fix), true)...)
	} else if withExample && needsExample(finding) {
		lines = append(lines, exampleLines(jsString(field(objectOf(finding.Get("example")), "code")))...)
	}
	return lines
}

func findingLocation(finding *jsv.Object) string {
	file := finding.Get("file")
	if !jsv.Truthy(file) {
		return "Project"
	}
	line := finding.Get("line")
	if !jsv.Truthy(line) {
		return jsString(file)
	}
	location := jsString(file) + ":" + jsString(line)
	if column := finding.Get("column"); jsv.Truthy(column) {
		return location + ":" + jsString(column)
	}
	return location
}

func contextSuffix(finding *jsv.Object) string {
	if reason := finding.Get("contextualReason"); jsv.Truthy(reason) {
		return " (" + jsString(reason) + ")"
	}
	return ""
}

func reviewsFix(finding *jsv.Object) bool {
	return truthy(objectOf(finding.Get("fix")), "requiresReview")
}

func findingDescription(finding *jsv.Object) string {
	impact := ""
	if level := finding.Get("impactLevel"); jsv.Truthy(level) {
		impact = " " + jsString(level)
	}
	return impact + ": " + jsString(finding.Get("message")) + contextSuffix(finding)
}

func printSingleFinding(finding *jsv.Object, fixCommand string, print func(string)) {
	print(findingLocation(finding) + " " + FindingLabel(finding) + findingDescription(finding))
	for _, detail := range findingDetailLines(finding, true) {
		print(detail)
	}
	if reviewsFix(finding) && fixCommand != "" && truthy(finding, "id") {
		print("  After individual review: " + fixCommand + " --fix --only " + jsString(finding.Get("id")))
	}
}

// printFindingGroup prints the shared reason once, then each location with its own details one level further in,
// and the rule's generic example once.
func printFindingGroup(group []*jsv.Object, fixCommand string, print func(string)) {
	first := group[0]
	print("[" + jsString(first.Get("ruleId")) + "]" + findingDescription(first) + " (" +
		jskit.NumberToString(float64(len(group))) + " findings)")
	for _, finding := range group {
		id := ""
		if value := finding.Get("id"); jsv.Truthy(value) {
			id = " #" + jsString(value)
		}
		print("  " + findingLocation(finding) + id)
		for _, detail := range findingDetailLines(finding, false) {
			print("  " + detail)
		}
		if reviewsFix(finding) && fixCommand != "" && id != "" {
			print("    After individual review: " + fixCommand + " --fix --only " + jsString(finding.Get("id")))
		}
	}
	for _, finding := range group {
		if needsExample(finding) {
			for _, line := range exampleLines(jsString(field(objectOf(finding.Get("example")), "code"))) {
				print(line)
			}
			break
		}
	}
}

// printFindings is printFindings: the findings of a text report, each reason printed once for the findings that
// share it.
func printFindings(findings []*jsv.Object, fixCommand string, print func(string)) {
	for _, group := range groupByReason(findings) {
		if len(group) == 1 {
			printSingleFinding(group[0], fixCommand, print)
		} else {
			printFindingGroup(group, fixCommand, print)
		}
	}
}

// groupByReason is groupByReason(findings, findingReason): findings with the same rule, impact level, message and
// contextual reason, in the order of each group's first finding.
func groupByReason(findings []*jsv.Object) [][]*jsv.Object {
	var groups [][]*jsv.Object
	indexByKey := make(map[string]int, len(findings))
	for _, finding := range findings {
		key := findingReasonKey(finding)
		if index, ok := indexByKey[key]; ok {
			groups[index] = append(groups[index], finding)
			continue
		}
		indexByKey[key] = len(groups)
		groups = append(groups, []*jsv.Object{finding})
	}
	return groups
}

func findingReasonKey(finding *jsv.Object) string {
	reason := finding.Get("contextualReason")
	if jsv.Nullish(reason) {
		reason = ""
	}
	return jsv.MustStringify([]any{finding.Get("ruleId"), finding.Get("impactLevel"), finding.Get("message"), reason}, 0)
}

// HiddenFindingsLine is hiddenFindingsLine: how many contextual findings were held back and how to see them.
func HiddenFindingsLine(count jsv.Value) string {
	return jsString(count) + " lower-confidence finding(s) hidden: add --all-findings to show them."
}

// PrintFindingSections is printFindingSections: the default findings, then the shown contextual ones under their
// own heading. Without showContextual nothing is split.
func PrintFindingSections(findings []*jsv.Object, showContextual bool, printGroup func([]*jsv.Object), print func(string)) {
	others, needsReview := findingSections(findings, showContextual, nil)
	printGroup(others)
	if len(needsReview) > 0 {
		print(reviewHeading(len(needsReview)))
		printGroup(needsReview)
	}
}

func findingSections(findings []*jsv.Object, showContextual bool, alwaysShown []string) ([]*jsv.Object, []*jsv.Object) {
	var needsReview, others []*jsv.Object
	if showContextual {
		for _, finding := range findings {
			if truthy(finding, "contextualReason") && !slices.Contains(alwaysShown, finding.Str("ruleId")) {
				needsReview = append(needsReview, finding)
			} else {
				others = append(others, finding)
			}
		}
	}
	if len(needsReview) == 0 {
		return findings, nil
	}
	return others, needsReview
}

func reviewHeading(count int) string {
	return "Needs review (lower confidence): " + jskit.NumberToString(float64(count)) + " finding(s)"
}

// fixableIDs is the ids a "Fix all" line applies: fixable findings whose fix needs no review.
func fixableIDs(findings []*jsv.Object, needsReview func(fix *jsv.Object) bool, fixable func(*jsv.Object) bool) []jsv.Value {
	var ids []jsv.Value
	for _, finding := range findings {
		if fixable(finding) && !needsReview(objectOf(finding.Get("fix"))) {
			ids = append(ids, finding.Get("id"))
		}
	}
	return ids
}

func reviewMarked(fix *jsv.Object) bool { return truthy(fix, "requiresReview") }

func markedFixable(finding *jsv.Object) bool { return truthy(finding, "fixable") }

func hasFix(finding *jsv.Object) bool { return truthy(finding, "fix") }
