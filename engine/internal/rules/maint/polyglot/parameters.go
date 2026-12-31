package polyglot

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
)

// jsSpace is JavaScript's \s for the patterns below.
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	generatedName    = regexp.MustCompile(`(?i)(?:(?:^|/)(?:generated|__generated__)/)|(?:(?:^|[._])(?:generated|gen|g)\.[^.]+$)`)
	polyglotTestFile = regexp.MustCompile(`(?:^|/)(?:test_[^/]*\.py|[^/]*_test\.(?:py|go)|conftest\.py|[^/]+(?:Tests?|IT)\.(?:java|cs))$|(?:^|/)src/test/`)
	// FastAPI fills `Depends(...)` and `Security(...)` parameters, whatever function declares them.
	injectedPythonParameter = regexp.MustCompile(`\b(?:Depends|Security)` + jsSpace + `*\(`)
	// Java annotations (`@RequestParam`) and C# attributes (`[FromQuery]`) hand the parameter to a framework.
	javaInjectedParameter = regexp.MustCompile(`@(?:\w+\.)*(?:RequestParam|RequestHeader|PathVariable|RequestBody|CookieValue|RequestPart|ModelAttribute|RequestAttribute|SessionAttribute|Autowired|Value|PathParam|QueryParam|HeaderParam|FormParam|CookieParam|Context|Argument|InputArgument)\b`)
	// Axum, actix-web and Rocket fill these extractors from the request.
	rustInjectedParameter   = regexp.MustCompile(`:\s*(?:\w+::)*(?:State|Path|Query|Json|Form|Extension|TypedHeader|ReqData)\s*<`)
	csharpInjectedParameter = regexp.MustCompile(`\[` + jsSpace + `*(?:\w+\.)*(?:FromQuery|FromRoute|FromBody|FromForm|FromHeader|FromServices|FromKeyedServices|AsParameters)(?:Attribute)?\b`)
)

func isCallerSuppliedSlot(extension string, slot *match) bool {
	switch extension {
	case ".java":
		return !javaInjectedParameter.MatchString(slot.Text)
	case ".cs":
		return !csharpInjectedParameter.MatchString(slot.Text)
	case ".rs":
		return !rustInjectedParameter.MatchString(slot.Text)
	case ".py":
		return !injectedPythonParameter.MatchString(slot.Text)
	}
	return true
}

// countSlotsPerSignature counts each parameter slot toward the innermost signature that contains it.
func countSlotsPerSignature(signatures []*match, slots []int) []int {
	counts := make([]int, len(signatures))
	var open []int
	slot := 0
	closeBefore := func(offset int) {
		for len(open) > 0 && signatures[open[len(open)-1]].Range.ByteOffset.End <= offset {
			open = open[:len(open)-1]
		}
	}
	countSlotsBefore := func(offset int) {
		for ; slot < len(slots) && slots[slot] < offset; slot++ {
			closeBefore(slots[slot])
			if len(open) > 0 {
				counts[open[len(open)-1]]++
			}
		}
	}
	for index, signature := range signatures {
		countSlotsBefore(signature.Range.ByteOffset.Start)
		closeBefore(signature.Range.ByteOffset.Start)
		open = append(open, index)
	}
	countSlotsBefore(math.MaxInt)
	return counts
}

// stepThroughString moves one step inside a string literal; the returned quote is empty once it closes.
func stepThroughString(text string, index int, quote string) (int, string) {
	character, size := utf8.DecodeRuneInString(text[index:])
	if character == '\\' {
		index += size
		if index < len(text) {
			_, next := utf8.DecodeRuneInString(text[index:])
			index += next
		}
		return index, quote
	}
	if strings.HasPrefix(text[index:], quote) {
		return index + len(quote), ""
	}
	return index + size, quote
}

// pythonStarOffset is the byte offset of the first top-level `*` or `**` in a Python parameter list; keyword-only
// parameters follow it. It returns -1 when there is none.
func pythonStarOffset(signature *match) int {
	text := signature.Text
	depth := 0
	quote := ""
	var previous rune
	for index := 0; index < len(text); {
		if quote != "" {
			index, quote = stepThroughString(text, index, quote)
			continue
		}
		character, size := utf8.DecodeRuneInString(text[index:])
		// A comment is not code, so the `*` after `# options` still follows the `(` or `,` before the comment.
		if character == '#' {
			newline := strings.IndexByte(text[index:], '\n')
			if newline < 0 {
				return -1
			}
			index += newline
			continue
		}
		switch {
		case character == '"' || character == '\'':
			quote = string(character)
			if triple := strings.Repeat(quote, 3); strings.HasPrefix(text[index:], triple) {
				quote = triple
			}
			index += len(quote)
			previous = character
			continue
		case strings.ContainsRune("([{", character):
			depth++
		case strings.ContainsRune(")]}", character):
			depth--
		case character == '*' && depth == 1 && (previous == '(' || previous == ','):
			return signature.Range.ByteOffset.Start + index
		}
		if !jskit.IsWhitespace(character) {
			previous = character
		}
		index += size
	}
	return -1
}

// leadingWhitespace counts the line's leading whitespace in UTF-16 units; every JavaScript whitespace is one unit.
func leadingWhitespace(line string) int {
	return utf8.RuneCountInString(line) - utf8.RuneCountInString(jskit.TrimStart(line))
}

// hasPythonDecorator reports whether the Python function whose parameter list starts on defLine has a decorator. It
// walks up past blank lines, comments, deeper-indented lines and bracket closers (a multi-line decorator call) to the
// previous line at the function's own indentation.
func hasPythonDecorator(lines []string, defLine int) bool {
	indentation := 0
	if defLine >= 0 && defLine < len(lines) {
		indentation = leadingWhitespace(lines[defLine])
	}
	for index := min(defLine-1, len(lines)-1); index >= 0; index-- {
		line := lines[index]
		trimmed := jskit.Trim(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lineIndentation := leadingWhitespace(line)
		if lineIndentation > indentation || (lineIndentation == indentation && strings.ContainsAny(trimmed[:1], ")]}")) {
			continue
		}
		return lineIndentation == indentation && strings.HasPrefix(trimmed, "@")
	}
	return false
}

var lineBreak = regexp.MustCompile(`\r?\n`)

// dictatedByLanguage are the extensions whose sources are read to see who decides a signature.
var dictatedByLanguage = map[string]bool{".go": true, ".rs": true, ".cs": true, ".java": true, ".py": true}

func (s *scan) recordParameterLists(file string, matches []*match) error {
	if generatedName.MatchString(file) || reportcontext.TestPathKind(file) != "" || polyglotTestFile.MatchString(file) {
		return nil
	}
	limit := s.request.ParameterLimit(file)
	extension := jskit.ToLowerCase(jskit.NodeExtname(file))
	var signatures []*match
	for _, parsed := range matches {
		if parsed.RuleID == parameterListID {
			signatures = append(signatures, parsed)
		}
	}
	jskit.SortStable(signatures, func(left, right *match) int {
		return left.Range.ByteOffset.Start - right.Range.ByteOffset.Start
	})
	// Keyword-only Python parameters are named at each call, so they cannot be passed in the wrong order.
	type span struct{ start, end int }
	var keywordOnly []span
	if extension == ".py" {
		for _, signature := range signatures {
			if start := pythonStarOffset(signature); start >= 0 {
				keywordOnly = append(keywordOnly, span{start: start, end: signature.Range.ByteOffset.End})
			}
		}
	}
	var slots []int
	for _, parsed := range matches {
		if parsed.RuleID != parameterSlotID || !isCallerSuppliedSlot(extension, parsed) {
			continue
		}
		start := parsed.Range.ByteOffset.Start
		keyword := false
		for _, entry := range keywordOnly {
			if start >= entry.start && start < entry.end {
				keyword = true
				break
			}
		}
		if !keyword {
			slots = append(slots, start)
		}
	}
	jskit.SortStable(slots, func(left, right int) int { return left - right })
	if float64(len(slots)) <= limit {
		return nil
	}
	counts := countSlotsPerSignature(signatures, slots)
	var candidates []finding
	offsets := map[[2]int]int{}
	for index, signature := range signatures {
		count := counts[index]
		if float64(count) <= limit {
			continue
		}
		offsets[[2]int{signature.Range.Start.Line + 1, signature.Range.Start.Column + 1}] = signature.Range.ByteOffset.Start
		candidates = append(candidates, finding{File: file, Line: signature.Range.Start.Line + 1,
			Column: signature.Range.Start.Column + 1, RuleID: "long-parameter-list",
			Message: "This function takes " + strconv.Itoa(count) + " parameters (limit " + jskit.NumberToString(limit) +
				"). Group related parameters if callers can name them more clearly."})
	}
	if len(candidates) == 0 {
		return nil
	}
	absolute := filepath.Join(s.request.Root, filepath.FromSlash(file))
	// A decorator (`@router.get`, `@click.command`, `@pytest.fixture`) registers the function with a framework that
	// supplies its arguments.
	if extension == ".py" {
		source, err := observed.ReadFile(absolute)
		if err != nil {
			return err
		}
		lines := lineBreak.Split(string(source), -1)
		kept := candidates[:0]
		for _, candidate := range candidates {
			if !hasPythonDecorator(lines, candidate.Line-1) {
				kept = append(kept, candidate)
			}
		}
		candidates = kept
	}
	if len(candidates) == 0 {
		return nil
	}
	generated, err := s.hasGeneratedHeader(absolute, extension == ".rs")
	if err != nil {
		return err
	}
	if generated {
		return nil
	}
	if dictatedByLanguage[extension] {
		content, err := observed.ReadFile(absolute)
		if err != nil {
			return err
		}
		source := string(content)
		for index, candidate := range candidates {
			offset := offsets[[2]int{candidate.Line, candidate.Column}]
			if offset > len(source) {
				continue
			}
			if extension == ".go" && isWireInjector(source[:offset], source[offset:]) {
				candidates[index].ContextualReason = wireInjectorReason
				continue
			}
			candidates[index].ContextualReason = s.dictatedParameters(file, extension, source[:offset], source[offset:])
		}
	}
	s.findings = append(s.findings, candidates...)
	return nil
}
