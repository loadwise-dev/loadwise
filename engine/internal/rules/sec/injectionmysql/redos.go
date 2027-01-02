// `regex-catastrophic-backtracking`: a fixed regular expression that can backtrack exponentially or
// polynomially runs on request text. The pattern check is a small, conservative parser: anything it
// does not fully understand (backreferences, Unicode property escapes, the `v` flag, inline
// modifiers) is skipped rather than guessed.
package injectionmysql

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const redosRuleId = "regex-catastrophic-backtracking"

var redosRegexConstructors = map[string]bool{"RegExp": true}

// Methods called on the regex with the subject as the first argument, and string methods taking the
// regex.
var regexMethods = map[string]bool{"test": true, "exec": true}
var stringMethods = map[string]bool{"match": true, "matchAll": true, "replace": true, "replaceAll": true, "split": true, "search": true}

// String methods that cap the subject's length when given a fixed end, which bounds the
// backtracking.
var truncatingMethods = map[string]bool{"slice": true, "substring": true, "substr": true}

// Bounds the `const` alias chain followed to find a regex.
const redosMaxAliasDepth = 4

// backtrackingKindName is the BacktrackingKind of the TypeScript; "" is undefined.
type backtrackingKindName string

const (
	backtrackingExponential backtrackingKindName = "exponential"
	backtrackingPolynomial  backtrackingKindName = "polynomial"
)

type fixedRegexValue struct {
	source string
	flags  string
}

// regexUse is `RegexUse`: regex and subject may be nil (the TypeScript's undefined).
type regexUse struct {
	regex   *ast.Node
	subject *ast.Node
}

// ---- Analysis ----

func nullable(node *patternNode) bool {
	switch node.kind {
	case patternChar:
		return false
	case patternGroup:
		return nullable(node.body)
	case patternAlternation:
		for _, alternative := range node.alternatives {
			if nullable(alternative) {
				return true
			}
		}
		return false
	case patternSequence:
		for _, item := range node.items {
			if !nullable(item) {
				return false
			}
		}
		return true
	case patternQuantifier:
		return node.min == 0 || nullable(node.body)
	default:
		return true
	}
}

// The characters a non-empty match of `node` can start with.
func firstSet(node *patternNode) []codePointRange {
	switch node.kind {
	case patternChar:
		return node.ranges
	case patternGroup, patternQuantifier:
		return firstSet(node.body)
	case patternAlternation:
		ranges := []codePointRange{}
		for _, alternative := range node.alternatives {
			ranges = append(ranges, firstSet(alternative)...)
		}
		return normalize(ranges)
	case patternSequence:
		ranges := []codePointRange{}
		for _, item := range node.items {
			ranges = append(ranges, firstSet(item)...)
			if !nullable(item) {
				break
			}
		}
		return normalize(ranges)
	default:
		return []codePointRange{}
	}
}

// A quantifier that can choose how many times to repeat (`+`, `*`, `{2,4}`); `?` alone is too small
// to matter.
func isVariableRepeat(node *patternNode) bool {
	return node.kind == patternQuantifier && node.max > node.min && node.max > 1
}

// True when a variable repeat inside `node` could either take one more turn or stop and let
// `follow` (what comes after it, wrapping round to the outer loop's next iteration) take the same
// character.
func hasAmbiguousRepeat(node *patternNode, follow []codePointRange) bool {
	switch node.kind {
	case patternGroup:
		return hasAmbiguousRepeat(node.body, follow)
	case patternAlternation:
		for _, alternative := range node.alternatives {
			if hasAmbiguousRepeat(alternative, follow) {
				return true
			}
		}
		return false
	case patternSequence:
		after := follow
		// The single characters that close the sequence after the current item, or undefined once another item intervenes.
		closingRun := []codePointRange{}
		closingRunDefined := true
		for index := len(node.items) - 1; index >= 0; index-- {
			item := node.items[index]
			if isAmbiguousItem(item, after, closingRun, closingRunDefined, follow) {
				return true
			}
			single := unwrapGroups(item)
			if closingRunDefined && single.kind == patternChar {
				closingRun = concatRanges(closingRun, single.ranges)
			} else {
				closingRun = nil
				closingRunDefined = false
			}
			if nullable(item) {
				after = normalize(concatRanges(firstSet(item), after))
			} else {
				after = firstSet(item)
			}
		}
		return false
	case patternQuantifier:
		start := firstSet(node.body)
		if isVariableRepeat(node) && overlaps(start, follow) {
			return true
		}
		// A body that runs at most once is never followed by itself.
		if node.max > 1 {
			return hasAmbiguousRepeat(node.body, normalize(concatRanges(start, follow)))
		}
		return hasAmbiguousRepeat(node.body, follow)
	default:
		return false
	}
}

// `x{0,61}y` closing a sequence: the closing characters take the end of whatever text the sequence
// spans, and each turn of the repeat takes one character, so the repeat has one way to match it. Only a choice of where the sequence ends is left, and
// that needs the repeat or the closing characters to take a character that can follow the sequence.
func hasAmbiguousClosedRepeat(repeat *patternNode, after []codePointRange, closingRun []codePointRange, follow []codePointRange) bool {
	start := firstSet(repeat.body)
	if overlaps(start, after) && overlaps(normalize(concatRanges(start, closingRun)), follow) {
		return true
	}
	return hasAmbiguousRepeat(repeat.body, normalize(concatRanges(start, after)))
}

// One item of a sequence, read from the end: `after` is what follows it, `closingRun` the single
// characters between it and the end of the sequence (undefined when closingRunDefined is false), and `follow` what
// follows the sequence.
func isAmbiguousItem(item *patternNode, after []codePointRange, closingRun []codePointRange, closingRunDefined bool, follow []codePointRange) bool {
	if closingRunDefined && len(closingRun) > 0 && item.kind == patternQuantifier && isVariableRepeat(item) && unwrapGroups(item.body).kind == patternChar {
		return hasAmbiguousClosedRepeat(item, after, closingRun, follow)
	}
	return hasAmbiguousRepeat(item, after)
}

func unwrapGroups(node *patternNode) *patternNode {
	current := node
	for current.kind == patternGroup || (current.kind == patternSequence && len(current.items) == 1) {
		if current.kind == patternGroup {
			current = current.body
		} else {
			current = current.items[0]
		}
	}
	return current
}

// The character set at each position of an alternative made only of single characters, or
// undefined (ok is false) when its length can vary.
func fixedPositions(node *patternNode) (positions [][]codePointRange, ok bool) {
	unwrapped := unwrapGroups(node)
	if unwrapped.kind == patternChar {
		return [][]codePointRange{unwrapped.ranges}, true
	}
	if unwrapped.kind != patternSequence {
		return nil, false
	}
	positions = [][]codePointRange{}
	for _, item := range unwrapped.items {
		itemPositions, itemOk := fixedPositions(item)
		if !itemOk {
			return nil, false
		}
		positions = append(positions, itemPositions...)
	}
	return positions, true
}

// Same-length fixed alternatives such as `ab|ac` match the same text only when every position
// overlaps; sharing a first character alone leaves each iteration one way to match.
func alternativesCanMatchSameText(left *patternNode, right *patternNode) bool {
	leftPositions, leftOk := fixedPositions(left)
	rightPositions, rightOk := fixedPositions(right)
	if leftOk && rightOk && len(leftPositions) == len(rightPositions) {
		for index, positionRanges := range leftPositions {
			if !overlaps(positionRanges, rightPositions[index]) {
				return false
			}
		}
		return true
	}
	return overlaps(firstSet(left), firstSet(right))
}

func hasOverlappingAlternatives(node *patternNode) bool {
	body := unwrapGroups(node)
	if body.kind != patternAlternation {
		return false
	}
	for index, alternative := range body.alternatives {
		for _, other := range body.alternatives[index+1:] {
			if alternativesCanMatchSameText(alternative, other) {
				return true
			}
		}
	}
	return false
}

// An unbounded loop whose iterations can split the same text in more than one way.
func isAmbiguousLoop(node *patternNode) bool {
	if node.kind != patternQuantifier || !math.IsInf(node.max, 1) {
		return false
	}
	return hasOverlappingAlternatives(node.body) || hasAmbiguousRepeat(node.body, firstSet(node.body))
}

// Lookaround bodies are skipped: they rarely loop, and their backtracking is cut off when they
// finish.
func someLoop(node *patternNode, predicate func(node *patternNode) bool) bool {
	if predicate(node) {
		return true
	}
	switch node.kind {
	case patternGroup, patternQuantifier:
		return someLoop(node.body, predicate)
	case patternAlternation:
		for _, alternative := range node.alternatives {
			if someLoop(alternative, predicate) {
				return true
			}
		}
		return false
	case patternSequence:
		for _, item := range node.items {
			if someLoop(item, predicate) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// The characters an unbounded repeat of a single character set matches (`\s+`, `[\w-]*`, `(?:.)*`),
// or undefined (ok is false). An optional repeat (`(?:\d+)?`, as in ms@0.7.0's duration pattern) counts too: it
// is a repeat that may be empty.
func repeatedCharacters(node *patternNode) (ranges []codePointRange, ok bool) {
	repeat := unwrapGroups(node)
	if repeat.kind == patternQuantifier && repeat.max == 1 {
		repeat = unwrapGroups(repeat.body)
	}
	if repeat.kind != patternQuantifier || !math.IsInf(repeat.max, 1) {
		return nil, false
	}
	body := unwrapGroups(repeat.body)
	if body.kind == patternChar {
		return body.ranges, true
	}
	return nil, false
}

// Whether matching `node` can fail at some position: it needs a character, or it is an assertion or
// lookaround.
func canFail(node *patternNode) bool {
	return !nullable(node) || node.kind == patternAssert || node.kind == patternLookaround
}

func isEveryCharacter(ranges []codePointRange) bool {
	return len(ranges) == 1 && ranges[0][0] == 0 && ranges[0][1] == maxCodePoint
}

// The first atom of `node`, looking into groups and sequences, so `(^[\t ]*)` starts with `^`.
func leadingAtom(node *patternNode) *patternNode {
	current := node
	for current.kind == patternGroup || (current.kind == patternSequence && len(current.items) > 0) {
		if current.kind == patternGroup {
			current = current.body
		} else {
			current = current.items[0]
		}
	}
	return current
}

// `.*` alone, or a group that is `.*` after optional single characters only (`(\/?.*)`).
func isDotRunEnding(node *patternNode) bool {
	body := unwrapGroups(node)
	items := []*patternNode{body}
	if body.kind == patternSequence {
		items = body.items
	}
	if len(items) == 0 {
		return false
	}
	characters, ok := repeatedCharacters(items[len(items)-1])
	if !(ok && isEveryCharacter(characters)) {
		return false
	}
	for _, item := range items[:len(items)-1] {
		if !(!canFail(item) && len(edgeRunCharacters(item, false)) == 0) {
			return false
		}
	}
	return true
}

func isTrailingDotEndAnchor(items []*patternNode, index int, followed bool) bool {
	if followed || index == 0 {
		return false
	}
	first := leadingAtom(items[0])
	if first.kind != patternAssert || first.anchor != "^" {
		return false
	}
	tail := items[index+1:]
	if len(tail) != 1 || tail[0].kind != patternAssert || tail[0].anchor != "$" {
		return false
	}
	return isDotRunEnding(items[index])
}

// The characters of the unbounded character repeats inside `node` that one end of its match can
// begin with, because everything between that end and the repeat can match empty: `\s*` in
// `(?:\(?\w*\)?\s*=>)?` from the start, or in `(?:x\s*)+` from the end. Assertions and required
// characters stop the walk.
func edgeRunCharacters(node *patternNode, fromEnd bool) []codePointRange {
	if characters, ok := repeatedCharacters(node); ok {
		return characters
	}
	switch node.kind {
	case patternGroup:
		return edgeRunCharacters(node.body, fromEnd)
	case patternQuantifier:
		// A `{0}` body never runs. An unbounded loop whose body can match a single character
		// (`(?:a\s*)+`) is itself a run over those characters.
		if node.max == 0 {
			return []codePointRange{}
		}
		if !math.IsInf(node.max, 1) {
			return edgeRunCharacters(node.body, fromEnd)
		}
		return normalize(concatRanges(singleCharacters(node.body), edgeRunCharacters(node.body, fromEnd)))
	case patternAlternation:
		ranges := []codePointRange{}
		for _, alternative := range node.alternatives {
			ranges = append(ranges, edgeRunCharacters(alternative, fromEnd)...)
		}
		return normalize(ranges)
	case patternSequence:
		ranges := []codePointRange{}
		items := node.items
		if fromEnd {
			items = make([]*patternNode, len(node.items))
			for index, item := range node.items {
				items[len(node.items)-1-index] = item
			}
		}
		for _, item := range items {
			ranges = append(ranges, edgeRunCharacters(item, fromEnd)...)
			if canFail(item) {
				break
			}
		}
		return normalize(ranges)
	default:
		return []codePointRange{}
	}
}

// The characters `node` can match as a whole one-character match: `a` for `a\s*`.
func singleCharacters(node *patternNode) []codePointRange {
	switch node.kind {
	case patternChar:
		return node.ranges
	case patternGroup:
		return singleCharacters(node.body)
	case patternAlternation:
		ranges := []codePointRange{}
		for _, alternative := range node.alternatives {
			ranges = append(ranges, singleCharacters(alternative)...)
		}
		return normalize(ranges)
	case patternQuantifier:
		if node.max == 0 || node.min > 1 {
			return []codePointRange{}
		}
		return singleCharacters(node.body)
	case patternSequence:
		// An assertion limits where each turn can start, so turns cannot each take one character of a run.
		for _, item := range node.items {
			if item.kind == patternAssert || item.kind == patternLookaround {
				return []codePointRange{}
			}
		}
		required := []*patternNode{}
		for _, item := range node.items {
			if !nullable(item) {
				required = append(required, item)
			}
		}
		if len(required) > 1 {
			return []codePointRange{}
		}
		if len(required) == 1 {
			return singleCharacters(required[0])
		}
		ranges := []codePointRange{}
		for _, item := range node.items {
			ranges = append(ranges, singleCharacters(item)...)
		}
		return normalize(ranges)
	default:
		return []codePointRange{}
	}
}

// The items of a sequence with plain (unquantified, single-branch) groups spliced in, so
// `^a*(?:a+$)` is checked like `^a*a+$`.
func flattenGroups(items []*patternNode) []*patternNode {
	flattened := []*patternNode{}
	for _, item := range items {
		if item.kind != patternGroup || item.body.kind == patternAlternation {
			flattened = append(flattened, item)
			continue
		}
		if item.body.kind == patternSequence {
			flattened = append(flattened, flattenGroups(item.body.items)...)
		} else {
			flattened = append(flattened, flattenGroups([]*patternNode{item.body})...)
		}
	}
	return flattened
}

// Two unbounded repeats over overlapping characters with nothing required between them
// (`\s+.*\s+$`,
// `\w+\s*\w+$`) can split one run of n characters in n ways. The split is only retried when
// something after them can fail, so `/\d+\w*/` alone is quiet. Repeats of longer bodies
// (`(ab)+(ac)+`) are left alone: their first characters can overlap without any text matching both.
// A repeat at the edge of a group or loop counts too: the trailing `\s*` of `(?:\w+\(\)\s*)+` and
// a later `\s*` split the same run, as do `^\s*` and the `\s*` inside an optional `(?:\w*\s*=>)?`.
func hasAmbiguousRun(sequence []*patternNode, followed bool) bool {
	items := flattenGroups(sequence)
	// Characters of the repeats that the next item can take over because everything since them can
	// match empty.
	reachable := []codePointRange{}
	for index, item := range items {
		characters, hasCharacters := repeatedCharacters(item)
		var itemEdge []codePointRange
		if hasCharacters {
			itemEdge = characters
		} else {
			itemEdge = edgeRunCharacters(item, false)
		}
		if overlaps(reachable, itemEdge) && (followed || anyCanFail(items[index+1:])) && !isTrailingDotEndAnchor(items, index, followed) {
			return true
		}
		var trailing []codePointRange
		if hasCharacters {
			trailing = characters
		} else {
			trailing = edgeRunCharacters(item, true)
		}
		// A required character the earlier repeats also match (`,` after `.*`) lets a stretch of that
		// character split between those repeats and a later one that matches it too: `.*,.*`.
		absorbed := []codePointRange{}
		if item.kind == patternChar {
			absorbed = intersection(reachable, item.ranges)
		}
		if len(absorbed) > 0 {
			reachable = absorbed
		} else if canFail(item) {
			reachable = trailing
		} else {
			reachable = normalize(concatRanges(reachable, trailing))
		}
	}
	return false
}

// anyCanFail is `items.some(canFail)`.
func anyCanFail(items []*patternNode) bool {
	for _, item := range items {
		if canFail(item) {
			return true
		}
	}
	return false
}

// The characters both sets contain.
func intersection(left []codePointRange, right []codePointRange) []codePointRange {
	common := []codePointRange{}
	leftIndex := 0
	rightIndex := 0
	for leftIndex < len(left) && rightIndex < len(right) {
		leftLow, leftHigh := left[leftIndex][0], left[leftIndex][1]
		rightLow, rightHigh := right[rightIndex][0], right[rightIndex][1]
		from := max(leftLow, rightLow)
		to := min(leftHigh, rightHigh)
		if from <= to {
			common = append(common, codePointRange{from, to})
		}
		if leftHigh <= rightHigh {
			leftIndex++
		}
		if rightHigh <= leftHigh {
			rightIndex++
		}
	}
	return common
}

// Polynomial (O(n^2) or worse) backtracking anywhere in the pattern. `followed` says whether
// something after
// `node` can fail.
func hasPolynomialSequence(node *patternNode, followed bool) bool {
	switch node.kind {
	case patternGroup:
		return hasPolynomialSequence(node.body, followed)
	case patternQuantifier:
		// In a bounded repeat such as `(.*a){10}`, one turn's trailing run and the next turn's leading
		// run can split the same stretch, as two copies of the body in a row would.
		if node.max > 1 && !math.IsInf(node.max, 1) && hasAmbiguousRun([]*patternNode{node.body, node.body}, followed) {
			return true
		}
		return hasPolynomialSequence(node.body, followed)
	case patternAlternation:
		for _, alternative := range node.alternatives {
			if hasPolynomialSequence(alternative, followed) {
				return true
			}
		}
		return false
	case patternSequence:
		if hasAmbiguousRun(node.items, followed) {
			return true
		}
		for index, item := range node.items {
			if hasPolynomialSequence(item, followed || anyCanFail(node.items[index+1:])) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// A pattern branch that starts with an unbounded character repeat and ends at `$` (`\s*$`, `\d+$`)
// without a leading
// `^`: the search retries it from every position inside a run, and each retry rescans the rest of
// the run (trim@0.0.1).
func hasUnanchoredTrailingRun(tree *patternNode) bool {
	branches := []*patternNode{tree}
	if tree.kind == patternAlternation {
		branches = tree.alternatives
	}
	for _, branch := range branches {
		if branch.kind != patternSequence || len(branch.items) != 2 {
			continue
		}
		if _, ok := repeatedCharacters(branch.items[0]); ok && branch.items[1].kind == patternAssert && branch.items[1].anchor == "$" {
			return true
		}
	}
	return false
}

// 'exponential', 'polynomial', or undefined ("") for safe or unparsed patterns.
func backtrackingKind(source string, flags string) (kind backtrackingKindName) {
	if containsString(flags, 'v') {
		return ""
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			if _, isUnsupported := recovered.(unsupported); isUnsupported {
				kind = ""
				return
			}
			panic(recovered)
		}
	}()
	tree := createParser(source, flags)()
	if someLoop(tree, isAmbiguousLoop) {
		return backtrackingExponential
	}
	if hasPolynomialSequence(tree, false) || hasUnanchoredTrailingRun(tree) {
		return backtrackingPolynomial
	}
	return ""
}

// exponentialCanFail: an ambiguous loop only backtracks when something after it can refuse the text it took.
func exponentialCanFail(node *patternNode, followed bool) bool {
	switch node.kind {
	case patternGroup:
		return exponentialCanFail(node.body, followed)
	case patternQuantifier:
		return (followed && isAmbiguousLoop(node)) || exponentialCanFail(node.body, followed)
	case patternAlternation:
		return slices.ContainsFunc(node.alternatives, func(alternative *patternNode) bool {
			return exponentialCanFail(alternative, followed)
		})
	case patternSequence:
		for index, item := range node.items {
			if exponentialCanFail(item, followed || canRefuseText(item, node.items[index+1:])) {
				return true
			}
		}
	}
	return false
}

// canRefuseText: something after the loop can fail on every split of the text. A character the loop itself matches is
// satisfied when the loop gives one back, `$` is satisfied after a repeat of any character, and a word boundary or
// lookaround usually holds where the loop stops.
func canRefuseText(loop *patternNode, following []*patternNode) bool {
	looped := firstSet(loop)
	takesAll := false
	for _, item := range following {
		characters, isRepeat := repeatedCharacters(item)
		atom := unwrapGroups(item)
		switch {
		case isRepeat && isEveryCharacter(characters):
			takesAll = true
		case atom.kind == patternLookaround || (atom.kind == patternAssert && (atom.anchor == "" || takesAll)):
		case atom.kind == patternChar && slices.Equal(intersection(atom.ranges, looped), looped):
		case canFail(item):
			return true
		}
	}
	return false
}

// isUnboundedExponential: the pattern can take exponential time and nothing visible limits the text or its length.
func isUnboundedExponential(regex *fixedRegexValue, subject, call *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) bool {
	return !isTruncated(subject) && exponentialCanFail(createParser(regex.source, regex.flags)(), false) &&
		!injectionrequestforgery.IsTracedValueChecked(subject, call, trace, context, injectionrequestforgery.ValueChecks{LengthTests: true})
}

// ---- Rule ----

// literalText is the text of a string literal expression; ok is false where the TypeScript returns undefined.
func literalText(expression *ast.Node) (text string, ok bool) {
	if expression == nil {
		return "", false
	}
	node := skipOuterExpressions(expression)
	if node != nil && ast.IsStringLiteralLike(node) {
		return node.Text(), true
	}
	return "", false
}

// `{ source, flags }` for a regex literal, `RegExp('fixed')` / `new RegExp('fixed', 'flags')`, or a
// `const` holding one; undefined (nil) for anything built at runtime.
func fixedRegex(expression *ast.Node, typeChecker *checker.Checker, depth int) *fixedRegexValue {
	if expression == nil || depth > redosMaxAliasDepth {
		return nil
	}
	node := skipOuterExpressions(expression)
	if ast.IsRegularExpressionLiteral(node) {
		text := node.Text()
		closing := jskit.LastIndexOf(text, "/")
		return &fixedRegexValue{source: jskit.Slice(text, 1, closing), flags: jskit.SliceFrom(text, closing+1)}
	}
	if ast.IsIdentifier(node) {
		return fixedRegex(injection.InitializerOf(node, typeChecker), typeChecker, depth+1)
	}
	if !(ast.IsNewExpression(node) || ast.IsCallExpression(node)) {
		return nil
	}
	if !injection.IsGlobalName(skipOuterExpressions(tsx.Unreparse(node.Expression())), redosRegexConstructors, typeChecker) {
		return nil
	}
	pattern := astkit.Argument(node, 0)
	flagsArgument := astkit.Argument(node, 1)
	source, sourceOk := literalText(pattern)
	flags := ""
	flagsOk := true
	if flagsArgument != nil {
		flags, flagsOk = literalText(flagsArgument)
	}
	if !sourceOk || !flagsOk {
		return nil
	}
	return &fixedRegexValue{source: source, flags: flags}
}

// A cut at a huge literal such as `1e9` does not shorten the input in practice. A negative end
// is a prefix expression, not a numeric literal, so it never counts as a cap.
const maxTruncationLength = 10_000

// numericLiteralValue is Number(literal.text); NaN where JavaScript gives NaN.
func numericLiteralValue(literal *ast.Node) float64 {
	number, ok := jskit.ToNumber(literal.Text())
	if !ok {
		return math.NaN()
	}
	return number
}

func isShortLimit(limit *ast.Node) bool {
	return ast.IsNumericLiteral(limit) && numericLiteralValue(limit) <= maxTruncationLength
}

// `text.slice(0, 200)`: a fixed-length cut keeps the input short enough for polynomial patterns.
// `substring` swaps its arguments when the start is larger, so `substring(start, 200)` returns
// everything from 200 to `start`; it needs a literal start too.
func isTruncated(subject *ast.Node) bool {
	node := skipOuterExpressions(subject)
	if !ast.IsCallExpression(node) {
		return false
	}
	method := injection.MethodName(node)
	if method == "" || !truncatingMethods[method] {
		return false
	}
	arguments := tsx.Arguments(node)
	if len(arguments) != 2 {
		return false
	}
	last := skipOuterExpressions(tsx.Unreparse(arguments[1]))
	if method != "substring" {
		return isShortLimit(last)
	}
	first := skipOuterExpressions(tsx.Unreparse(arguments[0]))
	return ast.IsNumericLiteral(first) &&
		ast.IsNumericLiteral(last) &&
		math.Abs(numericLiteralValue(first)-numericLiteralValue(last)) <= maxTruncationLength
}

const parameterReason = "Contextual: the text is a function parameter, so the finding applies only if callers pass untrusted or very long input."

// The parameter a subject is built from (`input`, `String(input)`, `input.trim()`), or undefined (ok is false)
// for other values.
func parameterSubjectName(subject *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	node := skipOuterExpressions(subject)
	for ast.IsCallExpression(node) {
		callee := skipOuterExpressions(tsx.Unreparse(node.Expression()))
		var unwrapped *ast.Node
		if ast.IsPropertyAccessExpression(callee) {
			unwrapped = tsx.Unreparse(callee.Expression())
		} else {
			unwrapped = astkit.Argument(node, 0)
		}
		if unwrapped == nil {
			return "", false
		}
		node = skipOuterExpressions(unwrapped)
	}
	if !ast.IsIdentifier(node) {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return "", false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsParameterDeclaration(declaration) {
			return node.Text(), true
		}
	}
	return "", false
}

// The regex and the text it runs on, for `regex.test(text)` and `text.match(regex)` style calls.
func regexAndSubject(call *ast.Node) *regexUse {
	name := injection.MethodName(call)
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if name == "" || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := tsx.Unreparse(callee.Expression())
	if regexMethods[name] {
		return &regexUse{regex: receiver, subject: astkit.Argument(call, 0)}
	}
	if stringMethods[name] {
		return &regexUse{regex: astkit.Argument(call, 0), subject: receiver}
	}
	return nil
}

// How the backtracking grows with the input length, in the finding's wording.
var growthWording = map[backtrackingKindName]string{
	backtrackingExponential: "exponentially",
	backtrackingPolynomial:  "in polynomial time",
}

// A length cap silences only polynomial findings, so exponential ones are told to rewrite.
var remedyWording = map[backtrackingKindName]string{
	backtrackingExponential: "Rewrite the pattern to remove the nested or overlapping repetition so no part can match the same text in two ways; a length cap does not make it safe.",
	backtrackingPolynomial:  "Rewrite the pattern so no part can match the same text in two ways, or cap the input length first.",
}

func redosMessage(label string, kind backtrackingKindName) string {
	return "This regular expression can backtrack " + growthWording[kind] + " on `" + label + "` (ReDoS), blocking the event loop. " + remedyWording[kind]
}

// Only a repeated group can take exponential time.
var repeatedGroup = jsre.MustCompile(`\)[*+{]`, "")

// RedosCheckCall expects node to be a CallExpression.
func RedosCheckCall(node *ast.Node, context *model.SecurityRuleContext) {
	parts := regexAndSubject(node)
	if parts == nil || parts.regex == nil || parts.subject == nil || ast.IsSpreadElement(parts.subject) {
		return
	}
	regex := fixedRegex(parts.regex, context.Checker, 0)
	var kind backtrackingKindName
	if regex != nil && !(context.Scan.ProofOnly(redosRuleId) && !repeatedGroup.Test(regex.source)) {
		kind = backtrackingKind(regex.source, regex.flags)
	}
	// A cap keeps polynomial work small, but exponential backtracking is already catastrophic at a
	// few dozen characters, so a cut such as `slice(0, 254)` does not make it safe.
	if kind == "" || (kind == backtrackingPolynomial && isTruncated(parts.subject)) {
		return
	}
	if kind != backtrackingExponential && context.Scan.ProofOnly(redosRuleId) {
		return
	}
	trace := context.Taint.Trace(parts.subject, model.SinkKindRegexSubject, nil)
	if trace != nil {
		message := redosMessage(trace.Label, kind)
		if kind != backtrackingExponential || !isUnboundedExponential(regex, parts.subject, node, trace, context) {
			injection.ReportTraced(context, model.TracedReport{Node: node, RuleID: redosRuleId, Message: message, Trace: trace})
			return
		}
		details := rule.NewObject().Set("taint", trace).Set("confidence", confirmedConfidence).Set("confidenceReason", evidence.ExponentialRegex)
		contextual, _ := secmisc.HopReason(*trace)
		context.Report(node, redosRuleId, message, contextual, details)
		return
	}
	if parameterName, ok := parameterSubjectName(parts.subject, context.Checker); ok {
		reason := parameterReason
		injection.ReportTraced(context, model.TracedReport{Node: node, RuleID: redosRuleId, Message: redosMessage(parameterName, kind), ContextualReason: &reason})
	}
}
