// Port of lib/security/files/ci-shared.ts.
package secmisc

import (
	"unicode/utf16"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// Helpers shared by the GitLab CI, Azure Pipelines, CircleCI and Bitbucket Pipelines checks: a YAML parse that reads only
// the tree, script line positions, shell quoting analysis for variables that reach eval or inline code, and image tag
// checks. (Outside program jobs.)

// Scalar is the `Scalar<string>` of the `yaml` package.
// TODO(F-scan-program): no Go YAML dependency exists in engine/go.mod yet; the foundation decides the parser behind these shapes.
type Scalar struct {
	Value string
	// Range is nil when undefined: [start, valueEnd, nodeEnd].
	Range *[3]int
}

// YAMLPair is one `{ key, value }` item of a YAML mapping.
type YAMLPair struct {
	Key   any
	Value any
}

// YAMLMap is the `YAMLMap` of the `yaml` package.
type YAMLMap struct {
	Items []YAMLPair
}

// Report is `(ruleId, offset, message) => void`.
type Report func(ruleID string, offset int, message string)

// CiDocuments is what ParseCiDocuments returns.
type CiDocuments struct {
	Roots  []*YAMLMap
	Report Report
	// Findings is shared with Report, which appends to it, like the TS array.
	Findings *[]model.FileFinding
}

// Substitution is the text between the parentheses or backticks of a command substitution.
type Substitution struct {
	Start int
	End   int
}

// PrintsArguments is `printsArguments`.
var PrintsArguments = jsre.MustCompile(`^\s*(?:echo|printf)(?=\s|$)`, "")

// ParseCiDocuments is every mapping document of the file; a GitLab `spec:` header is a separate document. Nil when the
// TS returns undefined.
func ParseCiDocuments(text string) *CiDocuments {
	panic(rule.NotPorted("H-sec-misc", "ParseCiDocuments"))
}

// SortFindings sorts in place, like `Array.prototype.sort` (stable), and returns the same slice.
func SortFindings(findings []model.FileFinding) []model.FileFinding {
	jskit.SortStable(findings, func(first, second model.FileFinding) int {
		if lineDifference := first.Line() - second.Line(); lineDifference != 0 {
			return lineDifference
		}
		return first.Column() - second.Column()
	})
	return findings
}

// StringNode is the scalar when it holds a string and has a range, else nil.
func StringNode(node any) *Scalar {
	panic(rule.NotPorted("H-sec-misc", "StringNode"))
}

// MapNode is the mapping when `node` is one, else nil.
func MapNode(node any) *YAMLMap {
	panic(rule.NotPorted("H-sec-misc", "MapNode"))
}

// MapValues are the values of a mapping, such as the jobs under `jobs:`.
func MapValues(node any) []any {
	panic(rule.NotPorted("H-sec-misc", "MapValues"))
}

// ScriptStrings: a script is one string or a list of strings; GitLab also allows one level of nested lists.
func ScriptStrings(node any) []*Scalar {
	panic(rule.NotPorted("H-sec-misc", "ScriptStrings"))
}

// ListItemMaps is every mapping that is a list item, such as a step, without recursion so a deeply nested file cannot
// overflow the stack.
func ListItemMaps(root any) []*YAMLMap {
	panic(rule.NotPorted("H-sec-misc", "ListItemMaps"))
}

const (
	unquoted uint8 = iota
	singleQuoted
	doubleQuoted
	// Escaped characters and the text of a command substitution, which neither the shell nor eval re-reads as part of
	// the outer command.
	masked
)

const (
	backslash       = '\\'
	backtick        = '`'
	doubleQuote     = '"'
	singleQuote     = '\''
	dollar          = '$'
	openParenthesis = '('
	noUnit          = -1
)

// unitAt is `line[index]`: the UTF-16 unit, or noUnit where the TS string has no such index (undefined).
func unitAt(line []uint16, index int) int {
	if index < 0 || index >= len(line) {
		return noUnit
	}
	return int(line[index])
}

func backtickEnd(line []uint16, inner int) int {
	for index := inner; index < len(line); index++ {
		if line[index] == backslash {
			index++
		} else if line[index] == backtick {
			return index
		}
	}
	return len(line)
}

func substitutionEnd(line []uint16, inner int) int {
	// A nested $(...) starts its own quoting context even inside double quotes.
	var outerQuotes []uint8
	state := unquoted
	for index := inner; index < len(line); index++ {
		character := line[index]
		switch {
		case state == singleQuoted:
			if character == singleQuote {
				state = unquoted
			}
		case character == backslash:
			index++
		case character == backtick:
			index = backtickEnd(line, index+1)
		case character == doubleQuote:
			if state == doubleQuoted {
				state = unquoted
			} else {
				state = doubleQuoted
			}
		case character == dollar && unitAt(line, index+1) == openParenthesis:
			index++
			outerQuotes = append(outerQuotes, state)
			state = unquoted
		case state == unquoted && character == openParenthesis:
			outerQuotes = append(outerQuotes, state)
		case state == unquoted && character == singleQuote:
			state = singleQuoted
		case state == unquoted && character == ')':
			if len(outerQuotes) == 0 {
				return index
			}
			state = outerQuotes[len(outerQuotes)-1]
			outerQuotes = outerQuotes[:len(outerQuotes)-1]
		}
	}
	return len(line)
}

// maskSubstitution masks the command substitution opening at start, through its closing `)` or backtick or the end of the
// line, and returns the index of its last character.
func maskSubstitution(line []uint16, states []uint8, start int, substitutions *[]Substitution) int {
	opensWithBacktick := line[start] == backtick
	inner := start + 2
	if opensWithBacktick {
		inner = start + 1
	}
	var end int
	if opensWithBacktick {
		end = backtickEnd(line, inner)
	} else {
		end = substitutionEnd(line, inner)
	}
	// Uint8Array.fill clamps the end to the array's length.
	for index := start; index <= end && index < len(states); index++ {
		states[index] = masked
	}
	if substitutions != nil {
		*substitutions = append(*substitutions, Substitution{Start: inner, End: end})
	}
	return end
}

// QuoteStates is the quoting state of each character; the inner text of each command substitution is pushed to
// `substitutions` when it is not nil. The TS string is UTF-16: one state per UTF-16 unit, and Substitution holds UTF-16
// offsets.
func QuoteStates(line string, substitutions *[]Substitution) []uint8 {
	units := utf16.Encode([]rune(line))
	states := make([]uint8, len(units))
	state := unquoted
	index := 0
	for index < len(units) {
		character := units[index]
		switch {
		case state == singleQuoted:
			states[index] = singleQuoted
			if character == singleQuote {
				state = unquoted
			}
		case character == backslash:
			states[index] = masked
			if index+1 < len(units) {
				index++
				states[index] = masked
			}
		case character == backtick || (character == dollar && unitAt(units, index+1) == openParenthesis):
			index = maskSubstitution(units, states, index, substitutions)
		case state == doubleQuoted:
			states[index] = doubleQuoted
			if character == doubleQuote {
				state = unquoted
			}
		case character == singleQuote || character == doubleQuote:
			if character == singleQuote {
				state = singleQuoted
			} else {
				state = doubleQuoted
			}
			states[index] = state
		}
		index++
	}
	return states
}

func IsUnquoted(states []uint8, index int) bool {
	return index >= 0 && index < len(states) && states[index] == unquoted
}

// ReportShellInjections reports each untrusted variable that a script line hands to eval or inline code.
func ReportShellInjections(scripts []*Scalar, text string, untrustedVariable *jsre.Regexp, ruleID string, report Report) {
	panic(rule.NotPorted("H-sec-misc", "ReportShellInjections"))
}

func ReportMutableImage(node any, ruleID string, platform string, report Report) {
	panic(rule.NotPorted("H-sec-misc", "ReportMutableImage"))
}
