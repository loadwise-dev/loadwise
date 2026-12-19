// Port of lib/security/injection/regex-pattern.ts.
// The small, conservative regex parser behind `regex-catastrophic-backtracking`, plus the code point
// range helpers it builds on. Anything it does not fully understand (backreferences, Unicode
// property escapes, inline modifiers) throws `Unsupported`, and the caller treats the pattern as safe.
package injectionmysql

import (
	"math"
	"slices"
	"strconv"
	"unicode/utf16"
)

// codePointRange is an inclusive range of code points: [low, high].
type codePointRange [2]int

// patternKind is the `kind` discriminant of a PatternNode.
type patternKind string

const (
	patternChar        patternKind = "char"
	patternAssert      patternKind = "assert"
	patternGroup       patternKind = "group"
	patternLookaround  patternKind = "lookaround"
	patternAlternation patternKind = "alt"
	patternSequence    patternKind = "seq"
	patternQuantifier  patternKind = "quant"
)

// patternNode is a PatternNode of the TypeScript, a discriminated union held as one struct: char (ranges), assert
// (anchor), group and lookaround (body), alt (alternatives), seq (items) and quant (body, min, max).
type patternNode struct {
	kind patternKind
	// ranges of a char node.
	ranges []codePointRange
	// anchor of an assert node: '^' or '$' for an anchor; "" (absent) for a word boundary.
	anchor string
	// body of a group, lookaround or quant node.
	body         *patternNode
	alternatives []*patternNode
	items        []*patternNode
	// min and max of a quant node; max is +Inf for an unbounded repeat.
	min float64
	max float64
}

// classAtom is one escape or class member: a single code point, or the ranges of a class escape such as `\d`.
// hasRanges and hasCode say which member of the TypeScript interface is present.
type classAtom struct {
	ranges    []codePointRange
	hasRanges bool
	code      int
	hasCode   bool
}

type quantifierBounds struct {
	min    float64
	max    float64
	length int
}

const maxCodePoint = 0x10ffff
const upperToLowerOffset = 0x20
const maxGroupDepth = 64

var everyCharacter = []codePointRange{{0, maxCodePoint}}
var digitRanges = []codePointRange{{0x30, 0x39}}
var wordRanges = []codePointRange{
	{0x30, 0x39},
	{0x41, 0x5a},
	{0x5f, 0x5f},
	{0x61, 0x7a},
}
var spaceRanges = []codePointRange{
	{0x09, 0x0d},
	{0x20, 0x20},
	{0xa0, 0xa0},
	{0x1680, 0x1680},
	{0x2000, 0x200a},
	{0x2028, 0x2029},
	{0x202f, 0x202f},
	{0x205f, 0x205f},
	{0x3000, 0x3000},
	{0xfeff, 0xfeff},
}

// controlEscape is `controlEscapes[letter]`.
func controlEscape(letter uint16) (code int, found bool) {
	switch letter {
	case 'n':
		return 0x0a, true
	case 'r':
		return 0x0d, true
	case 't':
		return 0x09, true
	case 'v':
		return 0x0b, true
	case 'f':
		return 0x0c, true
	case '0':
		return 0x00, true
	}
	return 0, false
}

// classEscape is `classEscapes[letter]`.
func classEscape(letter uint16) (ranges []codePointRange, found bool) {
	switch letter {
	case 'd':
		return digitRanges, true
	case 'w':
		return wordRanges, true
	case 's':
		return spaceRanges, true
	}
	return nil, false
}

// unsupported is the `Unsupported` error: thrown (panicked) when the parser meets syntax it does not model; the
// pattern is then treated as safe.
type unsupported struct{}

// ---- Character sets: sorted, merged [low, high] code point ranges. ----

func normalize(ranges []codePointRange) []codePointRange {
	sorted := slices.Clone(ranges)
	slices.SortStableFunc(sorted, func(left codePointRange, right codePointRange) int { return left[0] - right[0] })
	merged := []codePointRange{}
	for _, current := range sorted {
		low, high := current[0], current[1]
		if len(merged) > 0 && low <= merged[len(merged)-1][1]+1 {
			last := &merged[len(merged)-1]
			last[1] = max(last[1], high)
		} else {
			merged = append(merged, codePointRange{low, high})
		}
	}
	return merged
}

func complement(ranges []codePointRange) []codePointRange {
	result := []codePointRange{}
	next := 0
	for _, current := range normalize(ranges) {
		low, high := current[0], current[1]
		if low > next {
			result = append(result, codePointRange{next, low - 1})
		}
		next = high + 1
	}
	if next <= maxCodePoint {
		result = append(result, codePointRange{next, maxCodePoint})
	}
	return result
}

func overlaps(left []codePointRange, right []codePointRange) bool {
	for _, leftRange := range left {
		for _, rightRange := range right {
			if leftRange[0] <= rightRange[1] && rightRange[0] <= leftRange[1] {
				return true
			}
		}
	}
	return false
}

// concatRanges is `[...left, ...right]`: a new list.
func concatRanges(lists ...[]codePointRange) []codePointRange {
	joined := []codePointRange{}
	for _, list := range lists {
		joined = append(joined, list...)
	}
	return joined
}

// Adds the other case of every ASCII letter in the set, for the `i` flag.
func foldCase(ranges []codePointRange) []codePointRange {
	folded := slices.Clone(ranges)
	for _, current := range ranges {
		low, high := current[0], current[1]
		for _, letters := range [][3]int{
			{0x41, 0x5a, upperToLowerOffset},
			{0x61, 0x7a, -upperToLowerOffset},
		} {
			from := max(low, letters[0])
			to := min(high, letters[1])
			if from <= to {
				folded = append(folded, codePointRange{from + letters[2], to + letters[2]})
			}
		}
	}
	return normalize(folded)
}

// ---- Parser: pattern text -> { kind: 'char' | 'assert' | 'group' | 'alt' | 'seq' | 'quant' |
// 'lookaround' } ----

// patternParser is the closure state of createParser. The source is held as UTF-16 code units: the TypeScript indexes
// the string (`source[position]`, `codePointAt`), and a lone surrogate after an escape is parsed as its own character.
type patternParser struct {
	source     []uint16
	position   int
	ignoreCase bool
	groupDepth int
}

// noUnit is what `peek` returns where the TypeScript reads `undefined`.
const noUnit = -1

// createParser returns the `parse` function of createParser(source, flags). The call panics with `unsupported` where
// the TypeScript throws `Unsupported`.
func createParser(source string, flags string) func() *patternNode {
	parser := &patternParser{
		source:     utf16.Encode([]rune(source)),
		ignoreCase: containsString(flags, 'i'),
	}
	return parser.parse
}

// containsString is `flags.includes(letter)` for an ASCII letter.
func containsString(text string, letter byte) bool {
	for index := 0; index < len(text); index++ {
		if text[index] == letter {
			return true
		}
	}
	return false
}

func (parser *patternParser) peek(offset int) int {
	index := parser.position + offset
	if index < 0 || index >= len(parser.source) {
		return noUnit
	}
	return int(parser.source[index])
}

func (parser *patternParser) atEnd() bool {
	return parser.position >= len(parser.source)
}

func (parser *patternParser) charNode(ranges []codePointRange) *patternNode {
	if parser.ignoreCase {
		return &patternNode{kind: patternChar, ranges: foldCase(ranges)}
	}
	return &patternNode{kind: patternChar, ranges: normalize(ranges)}
}

func (parser *patternParser) codePointAt() int {
	if parser.position < 0 || parser.position >= len(parser.source) {
		panic(unsupported{})
	}
	unit := parser.source[parser.position]
	codePoint := int(unit)
	if utf16.IsSurrogate(rune(unit)) && parser.position+1 < len(parser.source) {
		if combined := utf16.DecodeRune(rune(unit), rune(parser.source[parser.position+1])); combined != '\uFFFD' {
			codePoint = int(combined)
		}
	}
	if codePoint > 0xffff {
		parser.position += 2
	} else {
		parser.position++
	}
	return codePoint
}

// isHexDigits is `/^[0-9a-fA-F]+$/.test(digits)` for non-empty digits.
func isHexDigits(digits []uint16) bool {
	if len(digits) == 0 {
		return false
	}
	for _, unit := range digits {
		isDigit := unit >= '0' && unit <= '9'
		isLower := unit >= 'a' && unit <= 'f'
		isUpper := unit >= 'A' && unit <= 'F'
		if !isDigit && !isLower && !isUpper {
			return false
		}
	}
	return true
}

// parseHex is Number.parseInt(digits, 16) for digits that passed isHexDigits.
func parseHex(digits []uint16) int {
	text := string(utf16.Decode(digits))
	value, err := strconv.ParseInt(text, 16, 64)
	if err != nil {
		panic(unsupported{})
	}
	return int(value)
}

// sliceUnits is `source.slice(start, end)` for non-negative offsets.
func (parser *patternParser) sliceUnits(start int, end int) []uint16 {
	end = min(end, len(parser.source))
	if start >= end {
		return nil
	}
	return parser.source[start:end]
}

func (parser *patternParser) readHex(length int) int {
	digits := parser.sliceUnits(parser.position, parser.position+length)
	if len(digits) != length || !isHexDigits(digits) {
		panic(unsupported{})
	}
	parser.position += length
	return parseHex(digits)
}

// indexOfUnit is `source.indexOf(letter, from)`.
func (parser *patternParser) indexOfUnit(letter uint16, from int) int {
	for index := max(from, 0); index < len(parser.source); index++ {
		if parser.source[index] == letter {
			return index
		}
	}
	return -1
}

// A single code point escape (`\n`, `\x41`, `A`, `\u{41}`, `\.`), or a class escape's ranges.
func (parser *patternParser) readEscape(inClass bool) classAtom {
	parser.position++
	letterUnit := parser.peek(0)
	if letterUnit == noUnit {
		panic(unsupported{})
	}
	letter := uint16(letterUnit)
	parser.position++
	if ranges, found := classEscape(letter); found {
		return classAtom{ranges: ranges, hasRanges: true}
	}
	// letter.toLowerCase() only maps `D`, `W` and `S` to a class escape letter.
	if letter == 'D' || letter == 'W' || letter == 'S' {
		ranges, _ := classEscape(letter + ('a' - 'A'))
		return classAtom{ranges: complement(ranges), hasRanges: true}
	}
	if code, found := controlEscape(letter); found && !(letter == '0' && isAsciiDigit(parser.peek(0))) {
		return classAtom{code: code, hasCode: true}
	}
	if letter == 'x' {
		return classAtom{code: parser.readHex(2), hasCode: true}
	}
	if letter == 'u' && parser.peek(0) == '{' {
		closeIndex := parser.indexOfUnit('}', parser.position)
		if closeIndex < 0 {
			panic(unsupported{})
		}
		digits := parser.sliceUnits(parser.position+1, closeIndex)
		if len(digits) < 1 || len(digits) > 6 || !isHexDigits(digits) {
			panic(unsupported{})
		}
		parser.position = closeIndex + 1
		return classAtom{code: parseHex(digits), hasCode: true}
	}
	if letter == 'u' {
		return classAtom{code: parser.readHex(4), hasCode: true}
	}
	if inClass && letter == 'b' {
		return classAtom{code: 0x08, hasCode: true}
	}
	// Backreferences, `\k<name>`, `\p{...}`, `\c` and octal escapes change matching in ways not
	// modelled here.
	if isAsciiDigit(int(letter)) || letter == 'k' || letter == 'p' || letter == 'P' || letter == 'c' {
		panic(unsupported{})
	}
	return classAtom{code: int(letter), hasCode: true}
}

// isAsciiDigit is `/\d/.test(unit)` for one UTF-16 unit (-1 stands for the empty string).
func isAsciiDigit(unit int) bool {
	return unit >= '0' && unit <= '9'
}

func (parser *patternParser) readClassAtom() classAtom {
	if parser.peek(0) == '\\' {
		return parser.readEscape(true)
	}
	return classAtom{code: parser.codePointAt(), hasCode: true}
}

func (parser *patternParser) parseClass() *patternNode {
	parser.position++
	negated := parser.peek(0) == '^'
	if negated {
		parser.position++
	}
	ranges := []codePointRange{}
	for parser.peek(0) != ']' {
		if parser.atEnd() {
			panic(unsupported{})
		}
		start := parser.readClassAtom()
		if parser.peek(0) == '-' && parser.peek(1) != ']' && parser.peek(1) != noUnit && start.hasCode {
			parser.position++
			end := parser.readClassAtom()
			if !end.hasCode || end.code < start.code {
				panic(unsupported{})
			}
			ranges = append(ranges, codePointRange{start.code, end.code})
			continue
		}
		if start.hasRanges {
			ranges = append(ranges, start.ranges...)
		} else if start.hasCode {
			ranges = append(ranges, codePointRange{start.code, start.code})
		}
	}
	parser.position++
	members := ranges
	if parser.ignoreCase {
		members = foldCase(ranges)
	}
	if negated {
		return &patternNode{kind: patternChar, ranges: complement(members)}
	}
	return &patternNode{kind: patternChar, ranges: normalize(members)}
}

// The group kind for the text after `(`, consuming its `?:`, `?=`, `?<!` or `?<name>` prefix.
func (parser *patternParser) readGroupKind() patternKind {
	if parser.peek(0) != '?' {
		return patternGroup
	}
	opener := parser.sliceUnits(parser.position, parser.position+3)
	startsWith := func(prefix string) bool {
		if len(opener) < len(prefix) {
			return false
		}
		for index := 0; index < len(prefix); index++ {
			if opener[index] != uint16(prefix[index]) {
				return false
			}
		}
		return true
	}
	// ['?=', '?!'].includes(opener.slice(0, 2)) || ['?<=', '?<!'].includes(opener)
	isLookahead := len(opener) >= 2 && opener[0] == '?' && (opener[1] == '=' || opener[1] == '!')
	isLookbehind := len(opener) == 3 && opener[0] == '?' && opener[1] == '<' && (opener[2] == '=' || opener[2] == '!')
	if isLookahead || isLookbehind {
		if startsWith("?<") {
			parser.position += 3
		} else {
			parser.position += 2
		}
		return patternLookaround
	}
	nameEnd := parser.indexOfUnit('>', parser.position)
	if startsWith("?:") {
		parser.position += 2
	} else if startsWith("?<") && nameEnd > 0 {
		parser.position = nameEnd + 1
	} else {
		panic(unsupported{})
	}
	return patternGroup
}

func (parser *patternParser) parseGroup() *patternNode {
	parser.groupDepth++
	if parser.groupDepth > maxGroupDepth {
		parser.groupDepth--
		panic(unsupported{})
	}
	defer func() { parser.groupDepth-- }()
	parser.position++
	kind := parser.readGroupKind()
	body := parser.parseAlternation()
	if parser.peek(0) != ')' {
		panic(unsupported{})
	}
	parser.position++
	return &patternNode{kind: kind, body: body}
}

// Consumes `length` characters and returns `node`.
func (parser *patternParser) consume(length int, node *patternNode) *patternNode {
	parser.position += length
	return node
}

// bracesQuantifierLength is the length of the match of `/^\{\d+(,\d*)?\}/` at the position, or 0 when there is none.
func (parser *patternParser) bracesQuantifierLength() int {
	index := parser.position
	if parser.peek(0) != '{' {
		return 0
	}
	index++
	digitsStart := index
	for index < len(parser.source) && isAsciiDigit(int(parser.source[index])) {
		index++
	}
	if index == digitsStart {
		return 0
	}
	if index < len(parser.source) && parser.source[index] == ',' {
		index++
		for index < len(parser.source) && isAsciiDigit(int(parser.source[index])) {
			index++
		}
	}
	if index < len(parser.source) && parser.source[index] == '}' {
		return index + 1 - parser.position
	}
	return 0
}

func (parser *patternParser) parseAtom() *patternNode {
	character := parser.peek(0)
	if character == '^' || character == '$' {
		return parser.consume(1, &patternNode{kind: patternAssert, anchor: string(rune(character))})
	}
	if character == '(' {
		return parser.parseGroup()
	}
	if character == '[' {
		return parser.parseClass()
	}
	if character == '.' {
		return parser.consume(1, parser.charNode(everyCharacter))
	}
	if character == '\\' && (parser.peek(1) == 'b' || parser.peek(1) == 'B') {
		return parser.consume(2, &patternNode{kind: patternAssert})
	}
	if character == '\\' {
		escape := parser.readEscape(false)
		if escape.hasRanges {
			return parser.charNode(escape.ranges)
		}
		if !escape.hasCode {
			panic(unsupported{})
		}
		return parser.charNode([]codePointRange{{escape.code, escape.code}})
	}
	if character == '*' || character == '+' || character == '?' || character == ')' ||
		(character == '{' && parser.bracesQuantifierLength() > 0) {
		panic(unsupported{})
	}
	code := parser.codePointAt()
	return parser.charNode([]codePointRange{{code, code}})
}

// numberOfDigits is Number(digits) for a run of ASCII digits.
func numberOfDigits(digits []uint16) float64 {
	value, err := strconv.ParseFloat(string(utf16.Decode(digits)), 64)
	if err != nil && !math.IsInf(value, 0) {
		panic(unsupported{})
	}
	return value
}

// `{n}`, `{n,}`, `{n,m}`, `*`, `+`, `?` (lazy or not), or undefined.
func (parser *patternParser) readQuantifier() (bounds quantifierBounds, found bool) {
	character := parser.peek(0)
	switch {
	case character == '*':
		bounds = quantifierBounds{min: 0, max: math.Inf(1), length: 1}
	case character == '+':
		bounds = quantifierBounds{min: 1, max: math.Inf(1), length: 1}
	case character == '?':
		bounds = quantifierBounds{min: 0, max: 1, length: 1}
	case character == '{':
		length := parser.bracesQuantifierLength()
		if length == 0 {
			return quantifierBounds{}, false
		}
		// /^\{(\d+)(,(\d*))?\}/: the digits, then an optional comma and digits.
		inner := parser.source[parser.position+1 : parser.position+length-1]
		commaIndex := -1
		for index, unit := range inner {
			if unit == ',' {
				commaIndex = index
				break
			}
		}
		if commaIndex < 0 {
			minimum := numberOfDigits(inner)
			bounds = quantifierBounds{min: minimum, max: minimum, length: length}
		} else {
			minimum := numberOfDigits(inner[:commaIndex])
			maximum := math.Inf(1)
			if commaIndex+1 < len(inner) {
				maximum = numberOfDigits(inner[commaIndex+1:])
			}
			bounds = quantifierBounds{min: minimum, max: maximum, length: length}
		}
	default:
		return quantifierBounds{}, false
	}
	parser.position += bounds.length
	if parser.peek(0) == '?' {
		parser.position++
	}
	return bounds, true
}

func (parser *patternParser) parseSequence() *patternNode {
	items := []*patternNode{}
	for !parser.atEnd() && parser.peek(0) != '|' && parser.peek(0) != ')' {
		atom := parser.parseAtom()
		bounds, found := parser.readQuantifier()
		if !found {
			items = append(items, atom)
			continue
		}
		if atom.kind == patternAssert || atom.kind == patternLookaround {
			panic(unsupported{})
		}
		items = append(items, &patternNode{kind: patternQuantifier, body: atom, min: bounds.min, max: bounds.max})
	}
	return &patternNode{kind: patternSequence, items: items}
}

func (parser *patternParser) parseAlternation() *patternNode {
	alternatives := []*patternNode{parser.parseSequence()}
	for parser.peek(0) == '|' {
		parser.position++
		alternatives = append(alternatives, parser.parseSequence())
	}
	if len(alternatives) == 1 {
		return alternatives[0]
	}
	return &patternNode{kind: patternAlternation, alternatives: alternatives}
}

func (parser *patternParser) parse() *patternNode {
	tree := parser.parseAlternation()
	if !parser.atEnd() {
		panic(unsupported{})
	}
	return tree
}
