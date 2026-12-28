package rootunused

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const commentedCallReason = "A block of commented-out code in this file calls this function, so it may be kept for code that is meant to come back."

// calledInComments is whether a block comment has a line of code that calls the name. A single line with `//` is more
// often a call that was removed for good, so it does not count.
func calledInComments(comments []string, name string) bool {
	call := name + "("
	return slices.ContainsFunc(comments, func(comment string) bool {
		for position := 0; ; {
			found := strings.Index(comment[position:], call)
			if found < 0 {
				return false
			}
			start := position + found
			position = start + len(call)
			if isStatement(comment, start, position-1) {
				return true
			}
		}
	})
}

// How far past a call its closing parenthesis is looked for, so that unclosed ones cost no more than closed ones.
const maxCallLength = 500

// isStatement is whether the text around a call reads as code. Prose has a word or a space before a parenthesis, and
// goes on after the call. Only the text next to the call is read, so a long line costs no more than a short one.
func isStatement(comment string, name, opening int) bool {
	before := strings.TrimRight(comment[:name], " \t\r")
	spaced := len(before) < name
	assigned := strings.HasSuffix(before, "=") || spaced && (endsWithWord(before, "return") || endsWithWord(before, "await"))
	if !assigned && !startsLine(before) && !opensExpression(before, spaced) {
		return false
	}
	closing := closingParenthesis(comment, opening)
	if closing < 0 {
		return false
	}
	after := strings.TrimLeft(comment[closing+1:min(len(comment), closing+maxCallLength)], " \t\r")
	if after == "" || after[0] == '\n' || strings.HasPrefix(after, "*/") {
		// A call alone on its line can be an entry of a list in a header.
		return assigned
	}
	switch after[0] {
	case ';', ')', '}', '{':
		return true
	case ',':
		rest := strings.TrimLeft(after[1:], " \t\r")
		return rest == "" || rest[0] == '\n'
	case '.':
		return len(after) > 1 && isWordOrDollarByte(after[1])
	}
	return false
}

func endsWithWord(text, word string) bool {
	rest, found := strings.CutSuffix(text, word)
	return found && (rest == "" || !isWordOrDollarByte(rest[len(rest)-1]))
}

// startsLine also passes the `*` or `/*` that begins a line of a comment.
func startsLine(before string) bool {
	opening := strings.TrimRight(strings.TrimRight(before, "*"), "/")
	if len(opening) < len(before) {
		opening = strings.TrimRight(opening, " \t\r")
	}
	return opening == "" || strings.HasSuffix(opening, "\n")
}

// opensExpression is what else a call can follow. A `(` counts only when it is attached to what it belongs to.
func opensExpression(before string, spaced bool) bool {
	if before == "" {
		return true
	}
	if last := before[len(before)-1]; last != '(' {
		return strings.IndexByte("{};", last) >= 0
	}
	owner := before[:len(before)-1]
	return !spaced && owner != "" && (owner[len(owner)-1] == '(' || isWordOrDollarByte(owner[len(owner)-1]))
}

func closingParenthesis(text string, opening int) int {
	depth := 0
	var quote byte
	for position := opening; position < min(len(text), opening+maxCallLength); position++ {
		switch character := text[position]; {
		case quote != 0:
			if character == '\\' {
				position++
			} else if character == quote {
				quote = 0
			}
		case character == '"' || character == '\'' || character == '`':
			quote = character
		case character == '(':
			depth++
		case character == ')':
			if depth--; depth == 0 {
				return position
			}
		}
	}
	return -1
}

// blockComments are the `/* */` comments of the file. A `/*` inside a text, such as a glob, opens none.
func blockComments(sourceFile *ast.SourceFile) []string {
	text := sourceFile.Text()
	if !strings.Contains(text, "/*") {
		return nil
	}
	literalEnds := map[int]int{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		switch node.Kind {
		case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindTemplateHead, ast.KindTemplateMiddle,
			ast.KindTemplateTail, ast.KindRegularExpressionLiteral:
			literalEnds[tsx.Start(sourceFile, node)] = node.End()
		case ast.KindJsxText:
			literalEnds[node.Pos()] = node.End()
		}
	})
	var comments []string
	for position := 0; position < len(text); position++ {
		if end, literal := literalEnds[position]; literal && end > position {
			position = end - 1
			continue
		}
		switch {
		case strings.HasPrefix(text[position:], "//"):
			length := strings.IndexByte(text[position:], '\n')
			if length < 0 {
				return comments
			}
			position += length
		case strings.HasPrefix(text[position:], "/*"):
			length := strings.Index(text[position+2:], "*/")
			if length < 0 {
				return comments
			}
			comments = append(comments, text[position:position+length+4])
			position += length + 3
		}
	}
	return comments
}
