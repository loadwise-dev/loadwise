// Port of the parts of the npm `semver` package (7.8.6) that the MongoDB service loop check needs: validRange, subset
// and intersects, with the default options (not loose, no prereleases included). TODO(F-jskit): a shared semver port
// belongs in jskit; this copy stays private to the unit until it exists.
package servicecallsservice

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const (
	semverMaxLength        = 256
	semverMaxSafeInteger   = 9007199254740991
	semverMaxSafeBuildSize = semverMaxLength - 6
)

// makeSafeRegex is makeSafeRegex of semver/internal/re.js: unbounded repeats get a length bound.
func makeSafeRegex(value string) string {
	value = strings.ReplaceAll(value, `\s*`, `\s{0,1}`)
	value = strings.ReplaceAll(value, `\s+`, `\s{1,1}`)
	value = strings.ReplaceAll(value, `\d*`, `\d{0,`+strconv.Itoa(semverMaxLength)+`}`)
	value = strings.ReplaceAll(value, `\d+`, `\d{1,`+strconv.Itoa(semverMaxLength)+`}`)
	value = strings.ReplaceAll(value, `[a-zA-Z0-9-]*`, `[a-zA-Z0-9-]{0,`+strconv.Itoa(semverMaxSafeBuildSize)+`}`)
	value = strings.ReplaceAll(value, `[a-zA-Z0-9-]+`, `[a-zA-Z0-9-]{1,`+strconv.Itoa(semverMaxSafeBuildSize)+`}`)
	return value
}

// The token sources of semver/internal/re.js, in its order.
const (
	semverNumericIdentifier      = `0|[1-9]\d*`
	semverNumericIdentifierLoose = `\d+`
	semverNonNumericIdentifier   = `\d*[a-zA-Z-][a-zA-Z0-9-]*`
	semverMainVersion            = `(` + semverNumericIdentifier + `)\.(` + semverNumericIdentifier + `)\.(` + semverNumericIdentifier + `)`
	semverMainVersionLoose       = `(` + semverNumericIdentifierLoose + `)\.(` + semverNumericIdentifierLoose + `)\.(` + semverNumericIdentifierLoose + `)`
	semverPrereleaseIdentifier   = `(?:` + semverNonNumericIdentifier + `|` + semverNumericIdentifier + `)`
	semverPrereleaseIdentLoose   = `(?:` + semverNonNumericIdentifier + `|` + semverNumericIdentifierLoose + `)`
	semverPrerelease             = `(?:-(` + semverPrereleaseIdentifier + `(?:\.` + semverPrereleaseIdentifier + `)*))`
	semverPrereleaseLoose        = `(?:-?(` + semverPrereleaseIdentLoose + `(?:\.` + semverPrereleaseIdentLoose + `)*))`
	semverBuildIdentifier        = `[a-zA-Z0-9-]+`
	semverBuild                  = `(?:\+(` + semverBuildIdentifier + `(?:\.` + semverBuildIdentifier + `)*))`
	semverFullPlain              = `v?` + semverMainVersion + semverPrerelease + `?` + semverBuild + `?`
	semverFull                   = `^` + semverFullPlain + `$`
	semverLoosePlain             = `[v=\s]*` + semverMainVersionLoose + semverPrereleaseLoose + `?` + semverBuild + `?`
	semverGtlt                   = `((?:<|>)?=?)`
	semverXRangeIdentifier       = semverNumericIdentifier + `|x|X|\*`
	semverXRangePlain            = `[v=\s]*(` + semverXRangeIdentifier + `)` +
		`(?:\.(` + semverXRangeIdentifier + `)` +
		`(?:\.(` + semverXRangeIdentifier + `)` +
		`(?:` + semverPrerelease + `)?` + semverBuild + `?` +
		`)?)?`
	semverXRange        = `^` + semverGtlt + `\s*` + semverXRangePlain + `$`
	semverLoneTilde     = `(?:~>?)`
	semverTildeTrim     = `(\s*)` + semverLoneTilde + `\s+`
	semverTilde         = `^` + semverLoneTilde + semverXRangePlain + `$`
	semverLoneCaret     = `(?:\^)`
	semverCaretTrim     = `(\s*)` + semverLoneCaret + `\s+`
	semverCaret         = `^` + semverLoneCaret + semverXRangePlain + `$`
	semverComparator    = `^` + semverGtlt + `\s*(` + semverFullPlain + `)$|^$`
	semverComparatorTrm = `(\s*)` + semverGtlt + `\s*(` + semverLoosePlain + `|` + semverXRangePlain + `)`
	semverHyphenRange   = `^\s*(` + semverXRangePlain + `)` + `\s+-\s+` + `(` + semverXRangePlain + `)` + `\s*$`
	semverStar          = `(<|>)?=?\s*\*`
	semverGte0          = `^\s*>=\s*0\.0\.0\s*$`
)

// Compiled once; the safe variant is what semver's own code matches with.
var (
	semverFullPattern           = jsre.MustCompile(makeSafeRegex(semverFull), "")
	semverBuildPattern          = jsre.MustCompile(makeSafeRegex(semverBuild), "")
	semverBuildStripPattern     = jsre.MustCompile(semverBuild, "g")
	semverXRangePattern         = jsre.MustCompile(makeSafeRegex(semverXRange), "")
	semverTildeTrimPattern      = jsre.MustCompile(makeSafeRegex(semverTildeTrim), "g")
	semverTildePattern          = jsre.MustCompile(makeSafeRegex(semverTilde), "")
	semverCaretTrimPattern      = jsre.MustCompile(makeSafeRegex(semverCaretTrim), "g")
	semverCaretPattern          = jsre.MustCompile(makeSafeRegex(semverCaret), "")
	semverComparatorPattern     = jsre.MustCompile(makeSafeRegex(semverComparator), "")
	semverComparatorTrimPattern = jsre.MustCompile(makeSafeRegex(semverComparatorTrm), "g")
	semverHyphenRangePattern    = jsre.MustCompile(makeSafeRegex(semverHyphenRange), "")
	semverStarPattern           = jsre.MustCompile(makeSafeRegex(semverStar), "")
	semverGte0Pattern           = jsre.MustCompile(makeSafeRegex(semverGte0), "")
	semverWhitespaceRuns        = jsre.MustCompile(`\s+`, "g")
	semverDigitsOnly            = jsre.MustCompile(`^[0-9]+$`, "")
)

// semverIdentifier is one prerelease identifier: a number below MAX_SAFE_INTEGER, or the text.
type semverIdentifier struct {
	text     string
	number   float64
	isNumber bool
}

// semverVersion is a SemVer instance.
type semverVersion struct {
	major      float64
	minor      float64
	patch      float64
	prerelease []semverIdentifier
	version    string
}

// parseSemverVersion is `new SemVer(text)`; false where it throws.
func parseSemverVersion(text string) (*semverVersion, bool) {
	if jskit.Length(text) > semverMaxLength {
		return nil, false
	}
	match := semverFullPattern.Exec(jskit.Trim(text))
	if match == nil {
		return nil, false
	}
	var version semverVersion
	for index, target := range []*float64{&version.major, &version.minor, &version.patch} {
		digits, _ := match.Group(index + 1)
		number, _ := strconv.ParseFloat(digits, 64)
		if number > semverMaxSafeInteger {
			return nil, false
		}
		*target = number
	}
	if prerelease, found := match.Group(4); found && prerelease != "" {
		for _, identifier := range strings.Split(prerelease, ".") {
			version.prerelease = append(version.prerelease, parseSemverIdentifier(identifier))
		}
	}
	version.version = jskit.NumberToString(version.major) + "." + jskit.NumberToString(version.minor) + "." + jskit.NumberToString(version.patch)
	if len(version.prerelease) > 0 {
		names := make([]string, len(version.prerelease))
		for index, identifier := range version.prerelease {
			names[index] = identifier.text
		}
		version.version += "-" + strings.Join(names, ".")
	}
	return &version, true
}

// parseSemverIdentifier reads one dot-separated part of a prerelease, numeric where it is a safe integer.
func parseSemverIdentifier(identifier string) semverIdentifier {
	if semverDigitsOnly.Test(identifier) {
		number, _ := strconv.ParseFloat(identifier, 64)
		if number >= 0 && number < semverMaxSafeInteger {
			return semverIdentifier{text: jskit.NumberToString(number), number: number, isNumber: true}
		}
	}
	return semverIdentifier{text: identifier}
}

// semverCompareIdentifiers is compareIdentifiers of semver/internal/identifiers.js.
func semverCompareIdentifiers(left, right semverIdentifier) int {
	if left.isNumber && right.isNumber {
		return semverCompareNumbers(left.number, right.number)
	}
	leftNumeric := left.isNumber || semverDigitsOnly.Test(left.text)
	rightNumeric := right.isNumber || semverDigitsOnly.Test(right.text)
	if leftNumeric && rightNumeric {
		leftNumber, _ := strconv.ParseFloat(left.text, 64)
		rightNumber, _ := strconv.ParseFloat(right.text, 64)
		return semverCompareNumbers(leftNumber, rightNumber)
	}
	switch {
	case left.isNumber == right.isNumber && left.text == right.text:
		return 0
	case leftNumeric && !rightNumeric:
		return -1
	case rightNumeric && !leftNumeric:
		return 1
	case jskit.CompareStrings(left.text, right.text) < 0:
		return -1
	}
	return 1
}

func semverCompareNumbers(left, right float64) int {
	if left == right {
		return 0
	}
	if left < right {
		return -1
	}
	return 1
}

// compare is SemVer.compare.
func (version *semverVersion) compare(other *semverVersion) int {
	if other.version == version.version {
		return 0
	}
	if main := version.compareMain(other); main != 0 {
		return main
	}
	return version.comparePre(other)
}

func (version *semverVersion) compareMain(other *semverVersion) int {
	if main := semverCompareNumbers(version.major, other.major); main != 0 {
		return main
	}
	if main := semverCompareNumbers(version.minor, other.minor); main != 0 {
		return main
	}
	return semverCompareNumbers(version.patch, other.patch)
}

func (version *semverVersion) comparePre(other *semverVersion) int {
	if len(version.prerelease) > 0 && len(other.prerelease) == 0 {
		return -1
	}
	if len(version.prerelease) == 0 && len(other.prerelease) > 0 {
		return 1
	}
	if len(version.prerelease) == 0 && len(other.prerelease) == 0 {
		return 0
	}
	for index := 0; ; index++ {
		hasLeft, hasRight := index < len(version.prerelease), index < len(other.prerelease)
		switch {
		case !hasLeft && !hasRight:
			return 0
		case !hasRight:
			return 1
		case !hasLeft:
			return -1
		}
		left, right := version.prerelease[index], other.prerelease[index]
		if left.isNumber == right.isNumber && left.text == right.text {
			continue
		}
		return semverCompareIdentifiers(left, right)
	}
}

// semverComparatorValue is a Comparator; a nil version is its ANY.
type semverComparatorValue struct {
	operator string
	version  *semverVersion
	value    string
}

// newSemverComparator is `new Comparator(text)`; false where it throws.
func newSemverComparator(text string) (*semverComparatorValue, bool) {
	text = strings.Join(splitWhitespaceRuns(jskit.Trim(text)), " ")
	match := semverComparatorPattern.Exec(text)
	if match == nil {
		return nil, false
	}
	comparator := &semverComparatorValue{}
	if operator, found := match.Group(1); found {
		comparator.operator = operator
	}
	if comparator.operator == "=" {
		comparator.operator = ""
	}
	versionText, _ := match.Group(2)
	if versionText == "" {
		return comparator, true
	}
	version, ok := parseSemverVersion(versionText)
	if !ok {
		return nil, false
	}
	comparator.version = version
	comparator.value = comparator.operator + version.version
	return comparator, true
}

// splitWhitespaceRuns is `text.split(/\s+/)`.
func splitWhitespaceRuns(text string) []string {
	return semverWhitespaceRuns.Split(text)
}

// semverCompare is cmp(version, operator, other) for the operators a comparator holds.
func semverCompare(version *semverVersion, operator string, other *semverVersion) bool {
	order := version.compare(other)
	switch operator {
	case "", "=":
		return order == 0
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	}
	return false
}

// test is Comparator.test for a parsed version.
func (comparator *semverComparatorValue) test(version *semverVersion) bool {
	if comparator.version == nil {
		return true
	}
	return semverCompare(version, comparator.operator, comparator.version)
}

// intersects is Comparator.intersects.
func (comparator *semverComparatorValue) intersects(other *semverComparatorValue) bool {
	if comparator.operator == "" {
		if comparator.value == "" {
			return true
		}
		return semverSatisfies(comparator.version, other.value)
	} else if other.operator == "" {
		if other.value == "" {
			return true
		}
		return semverSatisfies(other.version, comparator.value)
	}
	if strings.HasPrefix(comparator.value, "<0.0.0") || strings.HasPrefix(other.value, "<0.0.0") {
		return false
	}
	if strings.HasPrefix(comparator.operator, ">") && strings.HasPrefix(other.operator, ">") {
		return true
	}
	if strings.HasPrefix(comparator.operator, "<") && strings.HasPrefix(other.operator, "<") {
		return true
	}
	if comparator.version.version == other.version.version &&
		strings.Contains(comparator.operator, "=") && strings.Contains(other.operator, "=") {
		return true
	}
	if semverCompare(comparator.version, "<", other.version) &&
		strings.HasPrefix(comparator.operator, ">") && strings.HasPrefix(other.operator, "<") {
		return true
	}
	return semverCompare(comparator.version, ">", other.version) &&
		strings.HasPrefix(comparator.operator, "<") && strings.HasPrefix(other.operator, ">")
}

// semverRange is a Range: the union of comparator sets.
type semverRange struct {
	set [][]*semverComparatorValue
}

func isNullSet(comparator *semverComparatorValue) bool {
	return comparator.value == "<0.0.0-0"
}

func isAnyComparator(comparator *semverComparatorValue) bool {
	return comparator.value == ""
}

// maxSemverRangeLength is far above any real range. The patterns backtrack over a run of `v` or `=`, so a range of
// hundreds of thousands of them takes hours.
const maxSemverRangeLength = 10_000

// newSemverRange is `new Range(text)`; false where it throws.
func newSemverRange(text string) (*semverRange, bool) {
	raw := semverWhitespaceRuns.Replace(jskit.Trim(text), func(*jsre.Match) string { return " " })
	if len(raw) > maxSemverRangeLength {
		return nil, false
	}
	var set [][]*semverComparatorValue
	for _, segment := range strings.Split(raw, "||") {
		comparators, ok := parseSemverRange(jskit.Trim(segment))
		if !ok {
			return nil, false
		}
		if len(comparators) > 0 {
			set = append(set, comparators)
		}
	}
	if len(set) == 0 {
		return nil, false
	}
	if len(set) > 1 {
		set = reduceComparatorSets(set)
	}
	return &semverRange{set: set}, true
}

// reduceComparatorSets drops the sets no version satisfies, keeping the first where all of them are dropped. A set
// that matches any version replaces the rest.
func reduceComparatorSets(set [][]*semverComparatorValue) [][]*semverComparatorValue {
	var kept [][]*semverComparatorValue
	for _, comparators := range set {
		if !isNullSet(comparators[0]) {
			kept = append(kept, comparators)
		}
	}
	if len(kept) == 0 {
		return [][]*semverComparatorValue{set[0]}
	}
	if len(kept) == 1 {
		return kept
	}
	for _, comparators := range kept {
		if len(comparators) == 1 && isAnyComparator(comparators[0]) {
			return [][]*semverComparatorValue{comparators}
		}
	}
	return kept
}

// formatted is Range.range.
func (parsed *semverRange) formatted() string {
	var builder strings.Builder
	for setIndex, comparators := range parsed.set {
		if setIndex > 0 {
			builder.WriteString("||")
		}
		for comparatorIndex, comparator := range comparators {
			if comparatorIndex > 0 {
				builder.WriteString(" ")
			}
			builder.WriteString(jskit.Trim(comparator.value))
		}
	}
	return builder.String()
}

// parseSemverRange is Range.parseRange; false where it throws.
func parseSemverRange(text string) ([]*semverComparatorValue, bool) {
	text = semverBuildStripPattern.Replace(text, func(*jsre.Match) string { return "" })
	text = semverHyphenRangePattern.Replace(text, hyphenReplace)
	text = semverComparatorTrimPattern.Replace(text, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		second, _ := match.Group(2)
		third, _ := match.Group(3)
		return first + second + third
	})
	text = semverTildeTrimPattern.Replace(text, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		return first + "~"
	})
	text = semverCaretTrimPattern.Replace(text, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		return first + "^"
	})
	parts := strings.Split(text, " ")
	for index, part := range parts {
		parts[index] = parseComparator(part)
	}
	rangeList := splitWhitespaceRuns(strings.Join(parts, " "))
	comparators := make([]*semverComparatorValue, len(rangeList))
	for index, item := range rangeList {
		comparator, ok := newSemverComparator(replaceGte0(item))
		if !ok {
			return nil, false
		}
		comparators[index] = comparator
	}
	var ordered []*semverComparatorValue
	positions := map[string]int{}
	for _, comparator := range comparators {
		if isNullSet(comparator) {
			return []*semverComparatorValue{comparator}, true
		}
		if position, found := positions[comparator.value]; found {
			ordered[position] = comparator
			continue
		}
		positions[comparator.value] = len(ordered)
		ordered = append(ordered, comparator)
	}
	if len(ordered) > 1 {
		if position, found := positions[""]; found {
			ordered = append(ordered[:position], ordered[position+1:]...)
		}
	}
	return ordered, true
}

// parseComparator desugars carets, tildes, x-ranges and stars into plain comparators.
func parseComparator(comparator string) string {
	comparator = semverBuildPattern.Replace(comparator, func(*jsre.Match) string { return "" })
	comparator = replaceCarets(comparator)
	comparator = replaceTildes(comparator)
	comparator = replaceXRanges(comparator)
	return replaceStars(comparator)
}

func isX(identifier string) bool {
	return identifier == "" || jskit.ToLowerCase(identifier) == "x" || identifier == "*"
}

func invalidXRangeOrder(major, minor, patch string) bool {
	return (isX(major) && !isX(minor)) || (isX(minor) && patch != "" && !isX(patch))
}

// increment is `+value + 1` as text.
func increment(value string) string {
	number, _ := strconv.ParseFloat(value, 64)
	return jskit.NumberToString(number + 1)
}

func replaceTildes(comparator string) string {
	parts := splitWhitespaceRuns(jskit.Trim(comparator))
	for index, part := range parts {
		parts[index] = replaceTilde(part)
	}
	return strings.Join(parts, " ")
}

func replaceTilde(comparator string) string {
	return semverTildePattern.Replace(comparator, func(match *jsre.Match) string {
		major, _ := match.Group(1)
		minor, _ := match.Group(2)
		patch, _ := match.Group(3)
		prerelease, _ := match.Group(4)
		switch {
		case isX(major):
			return ""
		case isX(minor):
			return ">=" + major + ".0.0 <" + increment(major) + ".0.0-0"
		case isX(patch):
			return ">=" + major + "." + minor + ".0 <" + major + "." + increment(minor) + ".0-0"
		case prerelease != "":
			return ">=" + major + "." + minor + "." + patch + "-" + prerelease + " <" + major + "." + increment(minor) + ".0-0"
		}
		return ">=" + major + "." + minor + "." + patch + " <" + major + "." + increment(minor) + ".0-0"
	})
}

func replaceCarets(comparator string) string {
	parts := splitWhitespaceRuns(jskit.Trim(comparator))
	for index, part := range parts {
		parts[index] = replaceCaret(part)
	}
	return strings.Join(parts, " ")
}

func replaceCaret(comparator string) string {
	return semverCaretPattern.Replace(comparator, func(match *jsre.Match) string {
		major, _ := match.Group(1)
		minor, _ := match.Group(2)
		patch, _ := match.Group(3)
		prerelease, _ := match.Group(4)
		switch {
		case isX(major):
			return ""
		case isX(minor):
			return ">=" + major + ".0.0 <" + increment(major) + ".0.0-0"
		case isX(patch):
			if major == "0" {
				return ">=" + major + "." + minor + ".0 <" + major + "." + increment(minor) + ".0-0"
			}
			return ">=" + major + "." + minor + ".0 <" + increment(major) + ".0.0-0"
		}
		lower := ">=" + major + "." + minor + "." + patch
		if prerelease != "" {
			lower += "-" + prerelease
		}
		if major != "0" {
			return lower + " <" + increment(major) + ".0.0-0"
		}
		if minor == "0" {
			return lower + " <" + major + "." + minor + "." + increment(patch) + "-0"
		}
		return lower + " <" + major + "." + increment(minor) + ".0-0"
	})
}

func replaceXRanges(comparator string) string {
	parts := splitWhitespaceRuns(comparator)
	for index, part := range parts {
		parts[index] = replaceXRange(part)
	}
	return strings.Join(parts, " ")
}

func replaceXRange(comparator string) string {
	comparator = jskit.Trim(comparator)
	return semverXRangePattern.Replace(comparator, func(match *jsre.Match) string {
		replaced := match.Groups[0]
		gtlt, _ := match.Group(1)
		major, _ := match.Group(2)
		minor, _ := match.Group(3)
		patch, _ := match.Group(4)
		if invalidXRangeOrder(major, minor, patch) {
			return comparator
		}
		majorIsX := isX(major)
		minorIsX := majorIsX || isX(minor)
		patchIsX := minorIsX || isX(patch)
		if gtlt == "=" && patchIsX {
			gtlt = ""
		}
		prerelease := ""
		if majorIsX {
			if gtlt == ">" || gtlt == "<" {
				return "<0.0.0-0"
			}
			return "*"
		}
		if gtlt != "" && patchIsX {
			if minorIsX {
				minor = "0"
			}
			patch = "0"
			if gtlt == ">" {
				gtlt = ">="
				if minorIsX {
					major = increment(major)
					minor = "0"
					patch = "0"
				} else {
					minor = increment(minor)
					patch = "0"
				}
			} else if gtlt == "<=" {
				gtlt = "<"
				if minorIsX {
					major = increment(major)
				} else {
					minor = increment(minor)
				}
			}
			if gtlt == "<" {
				prerelease = "-0"
			}
			return gtlt + major + "." + minor + "." + patch + prerelease
		}
		if minorIsX {
			return ">=" + major + ".0.0" + prerelease + " <" + increment(major) + ".0.0-0"
		}
		if patchIsX {
			return ">=" + major + "." + minor + ".0" + prerelease + " <" + major + "." + increment(minor) + ".0-0"
		}
		return replaced
	})
}

// replaceStars removes `*`: it is AND-ed with everything else and ” means any version.
func replaceStars(comparator string) string {
	return semverStarPattern.Replace(jskit.Trim(comparator), func(*jsre.Match) string { return "" })
}

func replaceGte0(comparator string) string {
	return semverGte0Pattern.Replace(jskit.Trim(comparator), func(*jsre.Match) string { return "" })
}

// hyphenReplace turns `1.2.3 - 3.4.5` into `>=1.2.3 <=3.4.5`.
func hyphenReplace(match *jsre.Match) string {
	from, _ := match.Group(1)
	fromMajor, _ := match.Group(2)
	fromMinor, _ := match.Group(3)
	fromPatch, _ := match.Group(4)
	to, _ := match.Group(7)
	toMajor, _ := match.Group(8)
	toMinor, _ := match.Group(9)
	toPatch, _ := match.Group(10)
	toPrerelease, _ := match.Group(11)
	switch {
	case isX(fromMajor):
		from = ""
	case isX(fromMinor):
		from = ">=" + fromMajor + ".0.0"
	case isX(fromPatch):
		from = ">=" + fromMajor + "." + fromMinor + ".0"
	default:
		from = ">=" + from
	}
	switch {
	case isX(toMajor):
		to = ""
	case isX(toMinor):
		to = "<" + increment(toMajor) + ".0.0-0"
	case isX(toPatch):
		to = "<" + toMajor + "." + increment(toMinor) + ".0-0"
	case toPrerelease != "":
		to = "<=" + toMajor + "." + toMinor + "." + toPatch + "-" + toPrerelease
	default:
		to = "<=" + to
	}
	return jskit.Trim(from + " " + to)
}

// satisfiesSet is testSet: every comparator accepts the version, and a prerelease version needs a comparator on its
// own major.minor.patch that has a prerelease.
func satisfiesSet(set []*semverComparatorValue, version *semverVersion) bool {
	for _, comparator := range set {
		if !comparator.test(version) {
			return false
		}
	}
	if len(version.prerelease) == 0 {
		return true
	}
	for _, comparator := range set {
		if comparator.version == nil {
			continue
		}
		if len(comparator.version.prerelease) > 0 {
			allowed := comparator.version
			if allowed.major == version.major && allowed.minor == version.minor && allowed.patch == version.patch {
				return true
			}
		}
	}
	return false
}

// test is Range.test for a parsed version.
func (parsed *semverRange) test(version *semverVersion) bool {
	for _, set := range parsed.set {
		if satisfiesSet(set, version) {
			return true
		}
	}
	return false
}

// semverSatisfies is satisfies(version, rangeText): false for a range that does not parse.
func semverSatisfies(version *semverVersion, rangeText string) bool {
	parsed, ok := newSemverRange(rangeText)
	return ok && parsed.test(version)
}

// isSatisfiable says whether some version can satisfy every comparator of the set.
func isSatisfiable(comparators []*semverComparatorValue) bool {
	remaining := append([]*semverComparatorValue{}, comparators...)
	var testComparator *semverComparatorValue
	pop := func() {
		testComparator = remaining[len(remaining)-1]
		remaining = remaining[:len(remaining)-1]
	}
	pop()
	for len(remaining) > 0 {
		for _, other := range remaining {
			if !testComparator.intersects(other) {
				return false
			}
		}
		pop()
	}
	return true
}

// intersects is Range.intersects.
func (parsed *semverRange) intersects(other *semverRange) bool {
	for _, thisComparators := range parsed.set {
		if !isSatisfiable(thisComparators) {
			continue
		}
		for _, otherComparators := range other.set {
			if !isSatisfiable(otherComparators) {
				continue
			}
			if everyPairIntersects(thisComparators, otherComparators) {
				return true
			}
		}
	}
	return false
}

func everyPairIntersects(comparators []*semverComparatorValue, others []*semverComparatorValue) bool {
	for _, comparator := range comparators {
		for _, other := range others {
			if !comparator.intersects(other) {
				return false
			}
		}
	}
	return true
}

// semverValidRange is validRange: the normalized range text, false for an invalid range.
func semverValidRange(text string) (string, bool) {
	parsed, ok := newSemverRange(text)
	if !ok {
		return "", false
	}
	if formatted := parsed.formatted(); formatted != "" {
		return formatted, true
	}
	return "*", true
}

// semverIntersects is intersects(first, second); false where either range is invalid.
func semverIntersects(first, second string) bool {
	firstRange, ok := newSemverRange(first)
	if !ok {
		return false
	}
	secondRange, ok := newSemverRange(second)
	return ok && firstRange.intersects(secondRange)
}

// subsetResult is the true, false or null result of simpleSubset.
type subsetResult int

const (
	subsetFalse subsetResult = iota
	subsetTrue
	subsetNull
)

// semverSubset is subset(sub, dom); false where either range is invalid.
func semverSubset(sub, dom string) bool {
	if sub == dom {
		return true
	}
	subRange, ok := newSemverRange(sub)
	if !ok {
		return false
	}
	domRange, ok := newSemverRange(dom)
	if !ok {
		return false
	}
	sawNonNull := false
	for _, simpleSub := range subRange.set {
		isSub := false
		for _, simpleDom := range domRange.set {
			result := simpleSubset(simpleSub, simpleDom)
			sawNonNull = sawNonNull || result != subsetNull
			if result == subsetTrue {
				isSub = true
				break
			}
		}
		if isSub {
			continue
		}
		// The null set is a subset of everything, but null simple ranges in a complex range are ignored.
		if sawNonNull {
			return false
		}
	}
	return true
}

// simpleSubset says whether the comparator set sub lies within dom (see semver/ranges/subset.js).
func simpleSubset(sub, dom []*semverComparatorValue) subsetResult {
	minimumVersion := func() []*semverComparatorValue {
		comparator, _ := newSemverComparator(">=0.0.0")
		return []*semverComparatorValue{comparator}
	}
	if len(sub) == 1 && sub[0].version == nil {
		if len(dom) == 1 && dom[0].version == nil {
			return subsetTrue
		}
		sub = minimumVersion()
	}
	if len(dom) == 1 && dom[0].version == nil {
		dom = minimumVersion()
	}

	var equals []*semverVersion
	var greater, lesser *semverComparatorValue
	for _, comparator := range sub {
		switch comparator.operator {
		case ">", ">=":
			greater = higherGreater(greater, comparator)
		case "<", "<=":
			lesser = lowerLesser(lesser, comparator)
		default:
			equals = append(equals, comparator.version)
		}
	}
	if len(equals) > 1 {
		return subsetNull
	}

	// gtltComp of subset.js is undefined unless both bounds exist, and undefined !== 0.
	boundsMeet := false
	if greater != nil && lesser != nil {
		order := greater.version.compare(lesser.version)
		if order > 0 {
			return subsetNull
		} else if order == 0 && (greater.operator != ">=" || lesser.operator != "<=") {
			return subsetNull
		}
		boundsMeet = order == 0
	}

	for _, equal := range equals {
		if greater != nil && !semverSatisfies(equal, greater.value) {
			return subsetNull
		}
		if lesser != nil && !semverSatisfies(equal, lesser.value) {
			return subsetNull
		}
		for _, comparator := range dom {
			if !semverSatisfies(equal, comparator.value) {
				return subsetFalse
			}
		}
		return subsetTrue
	}

	hasDomLesser, hasDomGreater := false, false
	// If the subset has a prerelease, the superset needs a comparator with the same tuple and a prerelease.
	var needDomLesserPre, needDomGreaterPre *semverVersion
	if lesser != nil && len(lesser.version.prerelease) > 0 {
		needDomLesserPre = lesser.version
	}
	if greater != nil && len(greater.version.prerelease) > 0 {
		needDomGreaterPre = greater.version
	}
	// Exception: <1.2.3-0 is the same as <1.2.3.
	if needDomLesserPre != nil && len(needDomLesserPre.prerelease) == 1 &&
		lesser.operator == "<" && needDomLesserPre.prerelease[0].isNumber && needDomLesserPre.prerelease[0].number == 0 {
		needDomLesserPre = nil
	}

	sameTupleWithPrerelease := func(version *semverVersion, needed *semverVersion) bool {
		return version != nil && len(version.prerelease) > 0 &&
			version.major == needed.major && version.minor == needed.minor && version.patch == needed.patch
	}
	for _, comparator := range dom {
		hasDomGreater = hasDomGreater || comparator.operator == ">" || comparator.operator == ">="
		hasDomLesser = hasDomLesser || comparator.operator == "<" || comparator.operator == "<="
		if greater != nil {
			if needDomGreaterPre != nil && sameTupleWithPrerelease(comparator.version, needDomGreaterPre) {
				needDomGreaterPre = nil
			}
			if !allowsLowerBound(comparator, greater) {
				return subsetFalse
			}
		}
		if lesser != nil {
			if needDomLesserPre != nil && sameTupleWithPrerelease(comparator.version, needDomLesserPre) {
				needDomLesserPre = nil
			}
			if !allowsUpperBound(comparator, lesser) {
				return subsetFalse
			}
		}
		if comparator.operator == "" && (lesser != nil || greater != nil) && !boundsMeet {
			return subsetFalse
		}
	}

	// A < or > with nothing opposite in the dom is false, unless the other direction limits it.
	if greater != nil && hasDomLesser && lesser == nil && !boundsMeet {
		return subsetFalse
	}
	if lesser != nil && hasDomGreater && greater == nil && !boundsMeet {
		return subsetFalse
	}
	if needDomGreaterPre != nil || needDomLesserPre != nil {
		return subsetFalse
	}
	return subsetTrue
}

// allowsLowerBound reports whether a comparator of the superset leaves room for the subset's lower bound.
func allowsLowerBound(comparator, greater *semverComparatorValue) bool {
	if comparator.operator == ">" || comparator.operator == ">=" {
		higher := higherGreater(greater, comparator)
		return higher != comparator || higher == greater
	}
	return greater.operator != ">=" || comparator.test(greater.version)
}

// allowsUpperBound reports whether a comparator of the superset leaves room for the subset's upper bound.
func allowsUpperBound(comparator, lesser *semverComparatorValue) bool {
	if comparator.operator == "<" || comparator.operator == "<=" {
		lower := lowerLesser(lesser, comparator)
		return lower != comparator || lower == lesser
	}
	return lesser.operator != "<=" || comparator.test(lesser.version)
}

// higherGreater is higherGT: >=1.2.3 is lower than >1.2.3.
func higherGreater(current, candidate *semverComparatorValue) *semverComparatorValue {
	if current == nil {
		return candidate
	}
	order := current.version.compare(candidate.version)
	switch {
	case order > 0:
		return current
	case order < 0:
		return candidate
	case candidate.operator == ">" && current.operator == ">=":
		return candidate
	}
	return current
}

// lowerLesser is lowerLT: <=1.2.3 is higher than <1.2.3.
func lowerLesser(current, candidate *semverComparatorValue) *semverComparatorValue {
	if current == nil {
		return candidate
	}
	order := current.version.compare(candidate.version)
	switch {
	case order < 0:
		return current
	case order > 0:
		return candidate
	case candidate.operator == "<" && current.operator == "<=":
		return candidate
	}
	return current
}
