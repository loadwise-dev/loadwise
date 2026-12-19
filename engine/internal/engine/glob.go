package engine

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

// Port of createGlobMatcher of lib/shared/system/glob.ts, for the override globs of loadwise.config.json: `*` matches
// within a folder, `**` any depth, `?` one character and `{a,b}` alternatives; brackets stay literal. The engine
// cannot import the unit that owns the whole file (shared/system), which depends on this module's packages.

const maxBraceDepth = 8

type characterTest func(character uint16) bool

type globNodeKind int

const (
	globOne globNodeKind = iota
	globMany
	globEither
)

// One character, any run of characters from a set, or alternative sequences.
type globNode struct {
	kind    globNodeKind
	accepts characterTest
	options [][]globNode
}

// The automaton's states: one that reads a character, or one that moves on without reading. State 0 accepts.
type globState struct {
	accepts characterTest
	next    []int
}

func notSlash(character uint16) bool { return character != '/' }

// What a regular expression's `.` reads without the dotAll flag, which the earlier compiled patterns used.
func notLineTerminator(character uint16) bool {
	return character != '\n' && character != '\r' && character != 0x2028 && character != 0x2029
}

func anything(uint16) bool { return true }

func literalGlobNode(expected uint16) globNode {
	return globNode{kind: globOne, accepts: func(character uint16) bool { return character == expected }}
}

// pairBraces maps each opening brace that has a closing brace to whether it is a real alternation group. Braces
// nested deeper than maxBraceDepth stay paired but literal, so their commas and closers never alter an outer group.
func pairBraces(pattern []uint16) map[int]bool {
	closeOfOpen := map[int]int{}
	var openIndexes []int
	for index, character := range pattern {
		if character == '{' {
			openIndexes = append(openIndexes, index)
		} else if character == '}' && len(openIndexes) > 0 {
			closeOfOpen[openIndexes[len(openIndexes)-1]] = index
			openIndexes = openIndexes[:len(openIndexes)-1]
		}
	}
	// Unmatched openings stay literal and must not count toward the nesting depth of real pairs.
	pairs := map[int]bool{}
	var pairedCloses []int
	for index := range pattern {
		if closeIndex, paired := closeOfOpen[index]; paired {
			pairs[index] = len(pairedCloses) < maxBraceDepth
			pairedCloses = append(pairedCloses, closeIndex)
		} else if len(pairedCloses) > 0 && pairedCloses[len(pairedCloses)-1] == index {
			pairedCloses = pairedCloses[:len(pairedCloses)-1]
		}
	}
	return pairs
}

// Go's regexp is enough for both: the patterns hold only escaped literals and counts.
var (
	repeatedAnyDepth = regexp.MustCompile(`(?:\*\*/)+`)
	threeOrMoreStars = regexp.MustCompile(`\*{3,}`)
)

type openBrace struct {
	group     bool
	options   [][]globNode
	enclosing []globNode
}

func parseGlob(rawPattern string) []globNode {
	pattern := utf16.Encode([]rune(threeOrMoreStars.ReplaceAllString(repeatedAnyDepth.ReplaceAllString(rawPattern, "**/"), "**")))
	sequence := []globNode{}
	bracePairs := pairBraces(pattern)
	// Literal braces only mark their nesting; a group keeps its finished alternatives and the enclosing sequence.
	var openBraces []*openBrace
	at := func(index int) uint16 {
		if index < len(pattern) {
			return pattern[index]
		}
		return 0
	}
	for index := 0; index < len(pattern); {
		character := pattern[index]
		var innermost *openBrace
		if len(openBraces) > 0 {
			innermost = openBraces[len(openBraces)-1]
		}
		width := 1
		_, pairedBrace := bracePairs[index]
		switch {
		case character == '*' && at(index+1) == '*':
			slashFollows := at(index+2) == '/'
			anyDepth := globNode{kind: globMany, accepts: notLineTerminator}
			if slashFollows {
				sequence = append(sequence, globNode{kind: globEither, options: [][]globNode{{}, {anyDepth, literalGlobNode('/')}}})
				width = 3
			} else {
				sequence = append(sequence, anyDepth)
				width = 2
			}
		case character == '*':
			sequence = append(sequence, globNode{kind: globMany, accepts: notSlash})
		case character == '?':
			sequence = append(sequence, globNode{kind: globOne, accepts: notSlash})
		case character == '{' && pairedBrace:
			if bracePairs[index] {
				openBraces = append(openBraces, &openBrace{group: true, enclosing: sequence})
				sequence = []globNode{}
			} else {
				openBraces = append(openBraces, &openBrace{})
				sequence = append(sequence, literalGlobNode('{'))
			}
		case character == ',' && innermost != nil && innermost.group:
			innermost.options = append(innermost.options, sequence)
			sequence = []globNode{}
		case character == '}' && innermost != nil:
			openBraces = openBraces[:len(openBraces)-1]
			if innermost.group {
				innermost.options = append(innermost.options, sequence)
				sequence = append(innermost.enclosing, globNode{kind: globEither, options: innermost.options})
			} else {
				sequence = append(sequence, literalGlobNode('}'))
			}
		default:
			sequence = append(sequence, literalGlobNode(character))
		}
		index += width
	}
	return sequence
}

// globPattern is a compiled pattern. Matching follows every position of the pattern at once (a Thompson automaton),
// so its time is linear in the path for any pattern.
type globPattern struct {
	states  []globState
	initial []int
}

// compileSequence builds the states for `nodes` that continue to state `next`, and returns the first one.
func (p *globPattern) compileSequence(nodes []globNode, next int) int {
	start := next
	for index := len(nodes) - 1; index >= 0; index-- {
		node := nodes[index]
		switch node.kind {
		case globOne:
			p.states = append(p.states, globState{accepts: node.accepts, next: []int{start}})
			start = len(p.states) - 1
		case globEither:
			options := make([]int, len(node.options))
			for optionIndex, option := range node.options {
				options[optionIndex] = p.compileSequence(option, start)
			}
			p.states = append(p.states, globState{next: options})
			start = len(p.states) - 1
		default:
			p.states = append(p.states, globState{})
			loop := len(p.states) - 1
			p.states = append(p.states, globState{accepts: node.accepts, next: []int{loop}})
			body := len(p.states) - 1
			p.states[loop].next = []int{body, start}
			start = loop
		}
	}
	return start
}

func newGlobPattern(nodes []globNode) *globPattern {
	pattern := &globPattern{states: []globState{{}}}
	pattern.initial = pattern.step([]int{pattern.compileSequence(nodes, 0)})
	return pattern
}

// step returns the reading states and the accepting state reachable from `from` without reading a character.
func (p *globPattern) step(from []int) []int {
	reached := map[int]bool{}
	pending := append([]int{}, from...)
	var states []int
	for len(pending) > 0 {
		state := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if reached[state] {
			continue
		}
		reached[state] = true
		if p.states[state].accepts == nil {
			pending = append(pending, p.states[state].next...)
		}
		if state == 0 || p.states[state].accepts != nil {
			states = append(states, state)
		}
	}
	return states
}

func (p *globPattern) test(text string) bool {
	current := p.initial
	// Code units, as a regular expression without the unicode flag reads them.
	for _, character := range utf16.Encode([]rune(text)) {
		if len(current) == 0 {
			break
		}
		var targets []int
		for _, state := range current {
			if accepts := p.states[state].accepts; accepts != nil && accepts(character) {
				targets = append(targets, p.states[state].next...)
			}
		}
		current = p.step(targets)
	}
	for _, state := range current {
		if state == 0 {
			return true
		}
	}
	return false
}

func normalizeGlob(pattern string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(pattern, "\\", "/"), "./"), "/")
}

// globOrDescendant matches the pattern itself or anything below the folder it names.
func globOrDescendant(pattern string) *globPattern {
	below := globNode{kind: globEither, options: [][]globNode{{}, {literalGlobNode('/'), {kind: globMany, accepts: anything}}}}
	return newGlobPattern(append(parseGlob(pattern), below))
}

// createGlobMatcher: a pattern also matches everything below a folder it names, so "generated" and "generated/**"
// agree.
func createGlobMatcher(patterns []string) func(relativeFile string) bool {
	if len(patterns) == 0 {
		return func(string) bool { return false }
	}
	expressions := make([]*globPattern, len(patterns))
	for index, pattern := range patterns {
		expressions[index] = globOrDescendant(normalizeGlob(pattern))
	}
	return func(relativeFile string) bool {
		for _, expression := range expressions {
			if expression.test(relativeFile) {
				return true
			}
		}
		return false
	}
}
