package jsre

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// prefilter is a necessary condition for a match: every match of the pattern contains one of the literals, so a text
// that contains none of them has no match and the regexp2 engine need not run. With the i flag the literals are lower
// case and are compared ASCII-case-insensitively; because the regexp2 engine folds a few non-ASCII letters onto
// ASCII ones, leave texts containing those letters to the engine.
type prefilter struct {
	literals []string
	// anchors holds anchorOffset of each literal, when ignoreCase.
	anchors    []int
	ignoreCase bool
	hasLetters bool
	// exact: the pattern is that one literal and nothing else, so containing it is the match.
	exact bool
}

// minimumPrefilterLength keeps out literals that almost every text contains.
const minimumPrefilterLength = 2

// newPrefilter derives the literals from the pattern source; nil when the pattern has no usable set.
func newPrefilter(pattern string, flags string) *prefilter {
	if strings.Contains(flags, "v") {
		return nil
	}
	parser := &literalParser{pattern: pattern}
	result, ok := parser.alternation()
	if !ok || parser.position != len(pattern) || result.literals == nil {
		return nil
	}
	ignoreCase := strings.Contains(flags, "i")
	filter := &prefilter{ignoreCase: ignoreCase, exact: result.exact}
	for _, literal := range result.literals {
		// The regexp2 engine reads invalid UTF-8 in the text as U+FFFD, which a byte search would not find.
		if len(literal) < minimumPrefilterLength || strings.ContainsRune(literal, utf8.RuneError) {
			return nil
		}
		if ignoreCase {
			if !isASCII(literal) {
				return nil
			}
			literal = strings.ToLower(literal)
		}
		if hasASCIILetter(literal) {
			filter.hasLetters = true
		}
		filter.literals = append(filter.literals, literal)
		filter.anchors = append(filter.anchors, anchorOffset(literal))
	}
	if filter.exact && (len(filter.literals) != 1 || !isASCII(filter.literals[0])) {
		filter.exact = false
	}
	return filter
}

// verdict says whether the text can match: false means it cannot. decided is true when the answer is the match
// itself (an exact literal pattern).
func (f *prefilter) verdict(text string) (possible bool, decided bool) {
	if f.ignoreCase && f.hasLetters && !isASCII(text) && mayFoldToASCII(text) {
		return true, false
	}
	for index, literal := range f.literals {
		if f.ignoreCase && containsFoldASCII(text, literal, f.anchors[index]) || !f.ignoreCase && strings.Contains(text, literal) {
			return true, f.exact
		}
	}
	return false, true
}

// These are the only non-ASCII runes with an ASCII simple fold, upper or lower case.
func mayFoldToASCII(text string) bool {
	return strings.ContainsRune(text, kelvinSign) || strings.ContainsRune(text, 'ſ') ||
		strings.ContainsRune(text, dottedCapitalI) || strings.ContainsRune(text, dotlessSmallI)
}

// isASCII tests eight bytes at a time: it runs over the whole text before every case-insensitive prefilter.
func isASCII(text string) bool {
	const highBits = 0x8080808080808080
	for len(text) >= 8 {
		word := uint64(text[0]) | uint64(text[1])<<8 | uint64(text[2])<<16 | uint64(text[3])<<24 |
			uint64(text[4])<<32 | uint64(text[5])<<40 | uint64(text[6])<<48 | uint64(text[7])<<56
		if word&highBits != 0 {
			return false
		}
		text = text[8:]
	}
	for index := 0; index < len(text); index++ {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func hasASCIILetter(text string) bool {
	for index := 0; index < len(text); index++ {
		if lowerASCII(text[index]) >= 'a' && lowerASCII(text[index]) <= 'z' {
			return true
		}
	}
	return false
}

func lowerASCII(character byte) byte {
	if character >= 'A' && character <= 'Z' {
		return character + ('a' - 'A')
	}
	return character
}

// commonBytes are the bytes source text is full of, the most frequent first.
const commonBytes = " etaoinsr.(lcdu)pmfhg;,byvkwxjqz"

// anchorOffset picks the literal's least frequent byte: a search anchored there stops the fewest times.
func anchorOffset(literal string) int {
	anchor, rarest := 0, -1
	for offset := range len(literal) {
		rank := strings.IndexByte(commonBytes, literal[offset])
		if rank < 0 {
			return offset
		}
		if rank > rarest {
			anchor, rarest = offset, rank
		}
	}
	return anchor
}

// containsFoldASCII reports whether text contains literal (lower case) ignoring ASCII case. It jumps between the
// places where the literal's byte at anchor occurs in either case, which strings.IndexByte finds many bytes at a time.
func containsFoldASCII(text string, literal string, anchor int) bool {
	last := len(text) - len(literal)
	if last < 0 {
		return false
	}
	lower := literal[anchor]
	upper := lower
	if lower >= 'a' && lower <= 'z' {
		upper = lower - ('a' - 'A')
	}
	// The anchor byte of a match that starts at n is at position n of anchors.
	anchors := text[anchor : anchor+last+1]
	nextLower := strings.IndexByte(anchors, lower)
	nextUpper := -1
	if upper != lower {
		nextUpper = strings.IndexByte(anchors, upper)
	}
	for nextLower >= 0 || nextUpper >= 0 {
		if nextUpper < 0 || nextLower >= 0 && nextLower < nextUpper {
			if matchesFoldASCII(text[nextLower:nextLower+len(literal)], literal) {
				return true
			}
			nextLower = indexByteFrom(anchors, lower, nextLower+1)
			continue
		}
		if matchesFoldASCII(text[nextUpper:nextUpper+len(literal)], literal) {
			return true
		}
		nextUpper = indexByteFrom(anchors, upper, nextUpper+1)
	}
	return false
}

func indexByteFrom(text string, character byte, from int) int {
	found := strings.IndexByte(text[from:], character)
	if found < 0 {
		return -1
	}
	return from + found
}

func matchesFoldASCII(text string, literal string) bool {
	for offset := range len(literal) {
		if lowerASCII(text[offset]) != literal[offset] {
			return false
		}
	}
	return true
}

// headAlternative is a necessary condition for an anchored pattern, read from the start of the text alone: one of
// them holds where a match exists. It keeps a loop that tries the pattern on every tail of a text from reading every
// tail to its end.
type headAlternative struct {
	// afterSpace: the literal follows `\s*`.
	afterSpace bool
	literal    string
	ignoreCase bool
}

// anchoring reports whether every branch of the pattern starts with `^` (without the m flag), and the literals that
// must then be at the start; nil head when a branch requires none.
func anchoring(pattern string, flags string) (anchored bool, head []headAlternative) {
	if strings.ContainsAny(flags, "mv") {
		return false, nil
	}
	ignoreCase := strings.Contains(flags, "i")
	parser := &literalParser{pattern: pattern}
	complete := true
	for {
		if !strings.HasPrefix(pattern[parser.position:], "^") {
			return false, nil
		}
		parser.position++
		afterSpace := strings.HasPrefix(pattern[parser.position:], `\s*`)
		if afterSpace {
			parser.position += len(`\s*`)
		}
		start := parser.position
		literals := parser.prefixes()
		for _, literal := range literals {
			first, _ := utf8.DecodeRuneInString(literal)
			if strings.ContainsRune(literal, utf8.RuneError) || afterSpace && isSpace(first) || ignoreCase && !isASCII(literal) {
				literals = nil
				break
			}
			if ignoreCase {
				literal = strings.ToLower(literal)
			}
			head = append(head, headAlternative{afterSpace: afterSpace, literal: literal, ignoreCase: ignoreCase})
		}
		complete = complete && literals != nil
		parser.position = start
		if _, ok := parser.sequence(); !ok {
			return false, nil
		}
		if !parser.more() {
			break
		}
		if parser.peek() != '|' {
			return false, nil
		}
		parser.position++
	}
	if !complete {
		return true, nil
	}
	return true, head
}

// prefixes reads the literals one of which starts every match of the branch at the parser's position: a run of
// unquantified characters, or those of each branch of an unquantified group. nil when there is none.
func (p *literalParser) prefixes() []string {
	if group := strings.HasPrefix(p.pattern[p.position:], "(?:"); group {
		p.position += len("(?:")
		var union []string
		for {
			branch := p.prefixes()
			if branch == nil {
				return nil
			}
			union = append(union, branch...)
			if !p.skipBranchRest() || !p.more() {
				return nil
			}
			separator := p.peek()
			p.position++
			if separator == ')' {
				break
			}
		}
		if _, quantified, ok := p.quantifier(); !ok || quantified {
			return nil
		}
		return union
	}
	var run strings.Builder
	for p.more() && p.peek() != '|' && p.peek() != ')' {
		literal, _, isLiteral, ok := p.atom()
		if !ok || !isLiteral {
			break
		}
		if _, quantified, ok := p.quantifier(); !ok || quantified {
			break
		}
		run.WriteString(literal)
	}
	if run.Len() == 0 {
		return nil
	}
	return []string{run.String()}
}

// skipBranchRest moves to the end of the branch at the parser's position; false when an atom cannot be read.
func (p *literalParser) skipBranchRest() bool {
	for p.more() && p.peek() != '|' && p.peek() != ')' {
		if _, _, _, ok := p.atom(); !ok {
			return false
		}
		if _, _, ok := p.quantifier(); !ok {
			return false
		}
	}
	return true
}

// isSpace covers everything `\s` matches here; skipping one character too many only lets the engine decide.
func isSpace(character rune) bool {
	return unicode.IsSpace(character) || character == '\uFEFF'
}

func (h headAlternative) holds(text string) bool {
	if h.afterSpace {
		text = strings.TrimLeftFunc(text, isSpace)
	}
	if !h.ignoreCase {
		return strings.HasPrefix(text, h.literal)
	}
	start := text[:min(len(h.literal), len(text))]
	// The engine folds a few letters outside ASCII onto ASCII ones.
	if !isASCII(start) && hasASCIILetter(h.literal) {
		return true
	}
	return len(start) == len(h.literal) && matchesFoldASCII(start, h.literal)
}

func (r *Regexp) possibleAtStart(text string) bool {
	head := r.literals().head
	return head == nil || slices.ContainsFunc(head, func(alternative headAlternative) bool { return alternative.holds(text) })
}

// literalSet is what a piece of a pattern guarantees: every match of the piece contains one of literals. A nil
// literals guarantees nothing. exact marks a piece that is a single literal run with nothing else.
type literalSet struct {
	literals []string
	exact    bool
}

func (s literalSet) shortest() int {
	shortest := -1
	for _, literal := range s.literals {
		if shortest < 0 || len(literal) < shortest {
			shortest = len(literal)
		}
	}
	return shortest
}

// literalParser walks a JavaScript pattern. Whatever it does not understand it treats as an atom that guarantees
// nothing, consuming at least as much as JavaScript would, so the derived literals are always required; a structure
// it cannot follow (an unknown group) makes the parse fail.
type literalParser struct {
	pattern  string
	position int
}

func (p *literalParser) more() bool { return p.position < len(p.pattern) }

func (p *literalParser) peek() byte { return p.pattern[p.position] }

// alternation is `branch (| branch)*`, up to an unmatched `)` or the end.
func (p *literalParser) alternation() (literalSet, bool) {
	var union []string
	guaranteed := true
	branches := 0
	exact := false
	for {
		branch, ok := p.sequence()
		if !ok {
			return literalSet{}, false
		}
		branches++
		exact = branch.exact
		if branch.literals == nil {
			guaranteed = false
		}
		union = append(union, branch.literals...)
		if !p.more() || p.peek() != '|' {
			break
		}
		p.position++
	}
	if !guaranteed {
		return literalSet{}, true
	}
	return literalSet{literals: union, exact: exact && branches == 1}, true
}

// sequence is a concatenation of quantified atoms; its guarantee is the factor with the longest shortest literal.
func (p *literalParser) sequence() (literalSet, bool) {
	var best literalSet
	var run []byte
	atoms := 0
	onlyRun := true
	consider := func(candidate literalSet) {
		if candidate.literals != nil && candidate.shortest() > best.shortest() {
			best = candidate
		}
	}
	flush := func() {
		if len(run) > 0 {
			consider(literalSet{literals: []string{string(run)}})
		}
		run = nil
	}
	for p.more() && p.peek() != '|' && p.peek() != ')' {
		atoms++
		start := p.position
		literal, group, isLiteral, ok := p.atom()
		if !ok {
			return literalSet{}, false
		}
		atom := p.pattern[start:p.position]
		minimum, quantified, ok := p.quantifier()
		if !ok {
			return literalSet{}, false
		}
		if quantified {
			onlyRun = false
		}
		switch {
		case isLiteral && !quantified:
			run = append(run, literal...)
		case isLiteral:
			// The quantifier repeats only this character, so the run ends before it.
			flush()
		default:
			onlyRun = false
			// A required horizontal separator rules out longer words sharing a short prefix.
			if minimum > 0 && len(run) > 0 && atom == `[ \t]` {
				prefix := string(run)
				consider(literalSet{literals: []string{prefix + " ", prefix + "\t"}})
			}
			flush()
			if minimum > 0 && group.literals != nil {
				consider(group)
			}
		}
	}
	exact := onlyRun && atoms > 0 && best.literals == nil && len(run) > 0
	flush()
	best.exact = exact
	return best, true
}

// atom reads one atom. A literal character comes back as its UTF-8 bytes; a group comes back with its guarantee;
// anything else guarantees nothing.
func (p *literalParser) atom() (literal string, group literalSet, isLiteral bool, ok bool) {
	character := p.peek()
	switch character {
	case '\\':
		return p.escape()
	case '[':
		return "", literalSet{}, false, p.skipClass()
	case '(':
		group, ok := p.group()
		return "", group, false, ok
	case '.', '^', '$':
		p.position++
		return "", literalSet{}, false, true
	case '*', '+', '?', '{', '}', ']':
		// A quantifier with nothing to repeat, or a brace JavaScript reads as a literal: guarantee nothing.
		p.position++
		return "", literalSet{}, false, true
	}
	_, size := utf8.DecodeRuneInString(p.pattern[p.position:])
	literal = p.pattern[p.position : p.position+size]
	p.position += size
	return literal, literalSet{}, true, true
}

// escape reads `\x`: an escaped ASCII punctuation character is that character; every other escape guarantees nothing
// and consumes its payload.
func (p *literalParser) escape() (string, literalSet, bool, bool) {
	p.position++
	if !p.more() {
		return "", literalSet{}, false, false
	}
	character := p.peek()
	p.position++
	switch {
	case strings.IndexByte(`^$\.*+?()[]{}|/-,:;=!<>#&~@%'"`+"`", character) >= 0:
		return string(character), literalSet{}, true, true
	case character >= '0' && character <= '9':
		for p.more() && p.peek() >= '0' && p.peek() <= '9' {
			p.position++
		}
	case character == 'x':
		p.skipHex(2)
	case character == 'u':
		if p.more() && p.peek() == '{' {
			p.skipPast('}')
		} else {
			p.skipHex(4)
		}
	case character == 'c':
		if p.more() {
			p.position++
		}
	case character == 'p' || character == 'P':
		if p.more() && p.peek() == '{' {
			p.skipPast('}')
		}
	case character == 'k':
		if p.more() && p.peek() == '<' {
			p.skipPast('>')
		}
	case character >= utf8.RuneSelf:
		_, size := utf8.DecodeRuneInString(p.pattern[p.position-1:])
		p.position += size - 1
	}
	return "", literalSet{}, false, true
}

func (p *literalParser) skipHex(count int) {
	for range count {
		if !p.more() || !strings.ContainsRune("0123456789abcdefABCDEF", rune(p.peek())) {
			return
		}
		p.position++
	}
}

func (p *literalParser) skipPast(end byte) {
	if index := strings.IndexByte(p.pattern[p.position:], end); index >= 0 {
		p.position += index + 1
	}
}

// skipClass skips `[...]`. In JavaScript the first `]` closes the class, even right after `[` or `[^`.
func (p *literalParser) skipClass() bool {
	p.position++
	for p.more() {
		switch p.peek() {
		case '\\':
			p.position += 2
			continue
		case ']':
			p.position++
			return true
		}
		p.position++
	}
	return false
}

// group reads `(...)`: a capturing or non-capturing group keeps its guarantee, a lookaround guarantees nothing about
// the match, any other `(?` form (modifiers such as `(?i:`) fails the parse.
func (p *literalParser) group() (literalSet, bool) {
	p.position++
	lookaround := false
	rest := p.pattern[p.position:]
	switch {
	case strings.HasPrefix(rest, "?:"):
		p.position += 2
	case strings.HasPrefix(rest, "?=") || strings.HasPrefix(rest, "?!"):
		p.position += 2
		lookaround = true
	case strings.HasPrefix(rest, "?<=") || strings.HasPrefix(rest, "?<!"):
		p.position += 3
		lookaround = true
	case strings.HasPrefix(rest, "?<"):
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			return literalSet{}, false
		}
		p.position += end + 1
	case strings.HasPrefix(rest, "?"):
		return literalSet{}, false
	}
	inner, ok := p.alternation()
	if !ok || !p.more() || p.peek() != ')' {
		return literalSet{}, false
	}
	p.position++
	if lookaround {
		return literalSet{}, true
	}
	inner.exact = false
	return inner, true
}

// quantifier reads an optional quantifier and its lazy `?`; minimum is how often the atom must occur.
func (p *literalParser) quantifier() (minimum int, quantified bool, ok bool) {
	if !p.more() {
		return 1, false, true
	}
	switch p.peek() {
	case '*', '?':
		minimum = 0
	case '+':
		minimum = 1
	case '{':
		end := strings.IndexByte(p.pattern[p.position:], '}')
		if end < 0 {
			return 1, false, true
		}
		body := p.pattern[p.position+1 : p.position+end]
		low, _, _ := strings.Cut(body, ",")
		count, err := strconv.Atoi(low)
		if err != nil || low == "" || strings.Trim(body, "0123456789,") != "" || strings.Count(body, ",") > 1 {
			// Not a quantifier: JavaScript reads the brace as a literal, which the next atom guarantees nothing about.
			return 1, false, true
		}
		p.position += end
		minimum = count
	default:
		return 1, false, true
	}
	p.position++
	if p.more() && p.peek() == '?' {
		p.position++
	}
	return minimum, true, true
}
