// Port of lib/security/files/ci-shared.ts.
package secmisc

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// Helpers shared by the GitLab CI, Azure Pipelines, CircleCI and Bitbucket Pipelines checks: a YAML parse that reads only
// the tree, script line positions, shell quoting analysis for variables that reach eval or inline code, and image tag
// checks.

// Parse errors that still leave a usable document tree.
var tolerableErrors = map[yamlkit.ErrorCode]bool{
	"DUPLICATE_KEY":       true,
	"KEY_OVER_1024_CHARS": true,
	"TAG_RESOLVE_FAILED":  true,
}

// Report is `(ruleId, offset, message) => void`.
type Report func(ruleID string, offset int, message string)

// CiDocuments is what ParseCiDocuments returns.
type CiDocuments struct {
	Roots  []*yamlkit.Map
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

var (
	codeSink = jsre.MustCompile(
		`(?<![\w.-])(?:(eval|(?:pwsh|powershell)(?:\.exe)?\s+-(?:command|c))(?=\s)|((?:ba|da|k|z|a)?sh\s+-[abd-z]*c[a-z]*(?:\s+--)?|python[\d.]*\s+-c|node(?:js)?\s+(?:-e|--eval|-p|--print)|ruby\s+-e|perl\s+-[a-df-z]*e|php\s+-r)(?=\s))`,
		"gi",
	)
	commandPrefix = jsre.MustCompile(
		`^(?:!|if|then|do|else|elif|while|until|exec|sudo|time|command|builtin|env|--?[\w-]+|[A-Za-z_]\w*=.*)$`,
		"",
	)
	quotingPrintf = jsre.MustCompile(`^\s*printf\s+(?:-v\b|["']?[^"'\s]*%q)`, "")
	otherStream   = jsre.MustCompile(`[02-9]`, "")
	whitespaceRe  = jsre.MustCompile(`\s`, "")
	whitespaceRun = jsre.MustCompile(`\s+`, "g")
	cmdSepRe      = jsre.MustCompile(`[;&|({]`, "")
)

func isCommandEnd(ch uint16) bool {
	return ch == ';' || ch == '&' || ch == '|' || ch == ')'
}

func isWordEnd(ch uint16) bool {
	return ch == ' ' || ch == '\t' || ch == ';' || ch == '&' || ch == '|' || ch == '<' || ch == '>' || ch == '(' || ch == ')'
}

// ParseCiDocuments is every mapping document of the file; a GitLab `spec:` header is a separate document. Nil when the
// TS returns undefined.
func ParseCiDocuments(text string) *CiDocuments {
	lineCounter := &yamlkit.LineCounter{}
	options := yamlkit.NewOptions()
	options.LineCounter = lineCounter
	options.PrettyErrors = false
	stream := yamlkit.ParseAllDocuments(text, options)
	if stream == nil {
		return nil
	}
	for _, doc := range stream.Documents {
		for _, err := range doc.Errors {
			if !tolerableErrors[err.Code] {
				return nil
			}
		}
	}
	var roots []*yamlkit.Map
	for _, doc := range stream.Documents {
		if m := yamlkit.AsMap(doc.Contents); m != nil {
			roots = append(roots, m)
		}
	}
	findings := []model.FileFinding{}
	report := func(ruleID string, offset int, message string) {
		pos := lineCounter.LinePos(offset)
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", ruleID).Set("line", pos.Line).Set("column", pos.Column).Set("message", message))
	}
	return &CiDocuments{Roots: roots, Report: report, Findings: &findings}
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
func StringNode(node any) *yamlkit.Scalar {
	scalar := yamlkit.AsScalar(node)
	if scalar == nil || !scalar.HasRange {
		return nil
	}
	if _, ok := scalar.Value.(string); !ok {
		return nil
	}
	return scalar
}

// MapNode is the mapping when `node` is one, else nil.
func MapNode(node any) *yamlkit.Map {
	return yamlkit.AsMap(node)
}

// MapValues are the values of a mapping, such as the jobs under `jobs:`.
func MapValues(node any) []any {
	m := yamlkit.AsMap(node)
	if m == nil {
		return nil
	}
	values := make([]any, 0, len(m.Items))
	for _, pair := range m.Items {
		values = append(values, pair.Value)
	}
	return values
}

// ScriptStrings: a script is one string or a list of strings; GitLab also allows one level of nested lists.
func ScriptStrings(node any) []*yamlkit.Scalar {
	if single := StringNode(node); single != nil {
		return []*yamlkit.Scalar{single}
	}
	seq := yamlkit.AsSeq(node)
	if seq == nil {
		return nil
	}
	var out []*yamlkit.Scalar
	for _, item := range seq.Items {
		if nested := yamlkit.AsSeq(item); nested != nil {
			for _, sub := range nested.Items {
				if s := StringNode(sub); s != nil {
					out = append(out, s)
				}
			}
		} else if s := StringNode(item); s != nil {
			out = append(out, s)
		}
	}
	return out
}

// ListItemMaps is every mapping that is a list item, such as a step, without recursion so a deeply nested file
// cannot overflow the stack.
func ListItemMaps(root any) []*yamlkit.Map {
	type entry struct {
		node       any
		isListItem bool
	}
	var maps []*yamlkit.Map
	pending := []entry{{node: root, isListItem: false}}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if m := yamlkit.AsMap(current.node); m != nil {
			if current.isListItem {
				maps = append(maps, m)
			}
			for _, pair := range m.Items {
				pending = append(pending, entry{node: pair.Value, isListItem: false})
			}
		} else if seq := yamlkit.AsSeq(current.node); seq != nil {
			for _, item := range seq.Items {
				pending = append(pending, entry{node: item, isListItem: true})
			}
		}
	}
	return maps
}

type scriptLine struct {
	line   string
	offset int
	placed bool
}

func scriptLines(node *yamlkit.Scalar, text string) []scriptLine {
	start, end := 0, 0
	if node.HasRange {
		start, end = node.Range[0], node.Range[1]
	}
	value, _ := node.Value.(string)
	lines := strings.Split(value, "\n")
	if node.Type != yamlkit.ScalarBlockLiteral && len(lines) > 1 {
		out := make([]scriptLine, len(lines))
		for i, line := range lines {
			out[i] = scriptLine{line: line, offset: start, placed: false}
		}
		return out
	}
	source := jskit.Slice(text, start, end)
	cursor := 0
	out := make([]scriptLine, len(lines))
	for i, line := range lines {
		found := -1
		if line != "" {
			if idx := jskit.IndexOf(jskit.SliceFrom(source, cursor), line); idx >= 0 {
				found = cursor + idx
			}
		}
		if found < 0 {
			out[i] = scriptLine{line: line, offset: start, placed: false}
		} else {
			cursor = found + jskit.Length(line)
			out[i] = scriptLine{line: line, offset: start + found, placed: true}
		}
	}
	return out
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

func printsTextOut(command string, states []uint8) bool {
	if !PrintsArguments.Test(command) || quotingPrintf.Test(command) {
		return false
	}
	units := utf16.Encode([]rune(command))
	for index := 0; index < len(units); index++ {
		if units[index] == '>' && IsUnquoted(states, index) {
			prev := ""
			if index > 0 {
				prev = string(utf16.Decode(units[index-1 : index]))
			}
			if !otherStream.Test(prev) {
				return false
			}
		}
	}
	return true
}

func startsCommand(units []uint16, states []uint8, index int) bool {
	if index > 0 && units[index-1] == '/' {
		pathEnd := index
		for index > 0 && !isWordEnd(units[index-1]) {
			index--
		}
		if strings.Contains(string(utf16.Decode(units[index:pathEnd])), "=") {
			return false
		}
	}
	if index > 0 && !isWordEnd(units[index-1]) && units[index-1] != '{' {
		return false
	}
	for index > 0 {
		for index > 0 && whitespaceRe.Test(string(utf16.Decode(units[index-1:index]))) {
			index--
		}
		if index == 0 || (IsUnquoted(states, index-1) && cmdSepRe.Test(string(utf16.Decode(units[index-1:index])))) {
			return true
		}
		end := index
		for index > 0 && !(IsUnquoted(states, index-1) && isWordEnd(units[index-1])) {
			index--
		}
		if !commandPrefix.Test(string(utf16.Decode(units[index:end]))) {
			return false
		}
	}
	return true
}

func endOfCommand(units []uint16, states []uint8, from int) int {
	for index := from; index < len(units); index++ {
		if !IsUnquoted(states, index) {
			continue
		}
		if isCommandEnd(units[index]) || (units[index] == '#' && index > 0 && whitespaceRe.Test(string(utf16.Decode(units[index-1:index])))) {
			return index
		}
	}
	return len(units)
}

func nextWord(units []uint16, states []uint8, from int) (int, int) {
	start := from
	for start < len(units) && whitespaceRe.Test(string(utf16.Decode(units[start:start+1]))) {
		start++
	}
	end := start
	for end < len(units) && !(IsUnquoted(states, end) && isWordEnd(units[end])) {
		end++
	}
	return start, end
}

type shellInjection struct {
	index    int
	variable string
	sink     string
}

func byteToUTF16(text string, byteOffset int) int {
	if byteOffset <= 0 {
		return 0
	}
	if byteOffset >= len(text) {
		return jskit.Length(text)
	}
	return jskit.Length(text[:byteOffset])
}

func utf16ToByte(text string, utf16Offset int) int {
	if utf16Offset <= 0 {
		return 0
	}
	units := 0
	for idx, r := range text {
		if units >= utf16Offset {
			return idx
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return len(text)
}

func expandedVariables(text string, offset int, untrustedVariable *jsre.Regexp, states []uint8) []struct {
	index int
	name  string
} {
	if states == nil {
		states = QuoteStates(text, nil)
	}
	matches := untrustedVariable.All(text)
	var out []struct {
		index int
		name  string
	}
	for _, m := range matches {
		idx := byteToUTF16(text, m.Index)
		if idx < len(states) && (states[idx] == unquoted || states[idx] == doubleQuoted) {
			name, _ := m.Group(1)
			out = append(out, struct {
				index int
				name  string
			}{index: offset + idx, name: name})
		}
	}
	return out
}

func shellInjections(line string, untrustedVariable *jsre.Regexp) []shellInjection {
	var substitutions []Substitution
	states := QuoteStates(line, &substitutions)
	units := utf16.Encode([]rune(line))
	var injections []shellInjection
	nextSubstitution := 0
	lastByte := 0
	for {
		m := codeSink.ExecFrom(line, lastByte)
		if m == nil {
			break
		}
		full, _ := m.Group(0)
		lastByte = m.End()
		if full == "" {
			lastByte++
		}
		matchUTF16 := byteToUTF16(line, m.Index)
		if !IsUnquoted(states, matchUTF16) || !startsCommand(units, states, matchUTF16) {
			continue
		}
		afterSink := matchUTF16 + jskit.Length(full)
		var start, end int
		if _, ok := m.Group(1); ok {
			start, end = afterSink, endOfCommand(units, states, afterSink)
		} else {
			start, end = nextWord(units, states, afterSink)
		}
		sink := whitespaceRun.Replace(full, func(*jsre.Match) string { return " " })
		add := func(idx int, name string) {
			injections = append(injections, shellInjection{index: idx, variable: name, sink: sink})
		}
		for _, v := range expandedVariables(string(utf16.Decode(units[start:end])), start, untrustedVariable, states[start:end]) {
			add(v.index, v.name)
		}
		for nextSubstitution < len(substitutions) && substitutions[nextSubstitution].Start < start {
			nextSubstitution++
		}
		for ; nextSubstitution < len(substitutions) && substitutions[nextSubstitution].End <= end; nextSubstitution++ {
			innerStart := substitutions[nextSubstitution].Start
			innerEnd := substitutions[nextSubstitution].End
			inner := string(utf16.Decode(units[innerStart:innerEnd]))
			innerStates := QuoteStates(inner, nil)
			if printsTextOut(inner, innerStates) {
				for _, v := range expandedVariables(inner, innerStart, untrustedVariable, innerStates) {
					add(v.index, v.name)
				}
			}
		}
		if endByte := utf16ToByte(line, end); endByte > lastByte {
			lastByte = endByte
		}
	}
	return injections
}

func shellInjectionMessage(inj shellInjection) string {
	return fmt.Sprintf("`$%s` holds text the commit or branch author controls, and `%s` parses it as code, so the author can inject commands. Pass it as a separate argument or read it from the environment inside the script.", inj.variable, inj.sink)
}

// ReportShellInjections reports each untrusted variable that a script line hands to eval or inline code.
func ReportShellInjections(scripts []*yamlkit.Scalar, text string, untrustedVariable *jsre.Regexp, ruleID string, report Report) {
	for _, script := range scripts {
		for _, sl := range scriptLines(script, text) {
			for _, inj := range shellInjections(sl.line, untrustedVariable) {
				offset := sl.offset
				if sl.placed {
					offset = sl.offset + inj.index
				}
				report(ruleID, offset, shellInjectionMessage(inj))
			}
		}
	}
}

func mutableImageProblem(image string) string {
	if image == "" || strings.Contains(image, "$") || strings.Contains(image, "@") {
		return ""
	}
	rest := image[strings.LastIndex(image, "/")+1:]
	parts := strings.Split(rest, ":")
	tag := ""
	if len(parts) > 1 {
		tag = parts[1]
	}
	if tag != "" && strings.ToLower(tag) != "latest" {
		return ""
	}
	if tag != "" {
		return "uses the :latest tag"
	}
	return "has no tag"
}

func imageNode(node any) *yamlkit.Scalar {
	if s := StringNode(node); s != nil {
		return s
	}
	if m := MapNode(node); m != nil {
		return StringNode(m.Get("name", true))
	}
	return nil
}

// ReportMutableImage reports an unpinned or :latest CI image reference.
func ReportMutableImage(node any, ruleID string, platform string, report Report) {
	image := imageNode(node)
	if image == nil || !image.HasRange {
		return
	}
	trimmed := strings.TrimSpace(image.Value.(string))
	problem := mutableImageProblem(trimmed)
	if problem == "" {
		return
	}
	report(
		ruleID,
		image.Range[0],
		fmt.Sprintf(`%s image "%s" %s, so the job can run different code with this pipeline's secrets on a later run. Pin a version tag, or a digest for reproducible builds.`, platform, trimmed, problem),
	)
}
