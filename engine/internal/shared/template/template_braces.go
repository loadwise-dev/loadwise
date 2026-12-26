package template

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// blockClose is `/\/(?:if|each|await|key|snippet)\s*}/y` at `from`: the offset after the match, or -1. The pattern is
// sticky, so it is read in place instead of searching the rest of the text.
func blockCloseEnd(text string, from int) int {
	if charAt(text, from) != '/' {
		return -1
	}
	cursor := from + 1
	matched := false
	for _, word := range []string{"if", "each", "await", "key", "snippet"} {
		if len(text)-cursor >= len(word) && text[cursor:cursor+len(word)] == word {
			cursor += len(word)
			matched = true
			break
		}
	}
	if !matched {
		return -1
	}
	for {
		isSpace, width := isJavaScriptSpace(text, cursor)
		if !isSpace {
			break
		}
		cursor += width
	}
	if charAt(text, cursor) != '}' {
		return -1
	}
	return cursor + 1
}

var regexPrefixes = map[ast.Kind]bool{
	ast.KindOpenParenToken:    true,
	ast.KindOpenBracketToken:  true,
	ast.KindOpenBraceToken:    true,
	ast.KindCommaToken:        true,
	ast.KindSemicolonToken:    true,
	ast.KindTemplateHead:      true,
	ast.KindTemplateMiddle:    true,
	ast.KindReturnKeyword:     true,
	ast.KindIfKeyword:         true,
	ast.KindElseKeyword:       true,
	ast.KindThrowKeyword:      true,
	ast.KindCaseKeyword:       true,
	ast.KindTypeOfKeyword:     true,
	ast.KindVoidKeyword:       true,
	ast.KindDeleteKeyword:     true,
	ast.KindAwaitKeyword:      true,
	ast.KindYieldKeyword:      true,
	ast.KindInKeyword:         true,
	ast.KindInstanceOfKeyword: true,
}

var statementHeaders = map[ast.Kind]bool{
	ast.KindIfKeyword:    true,
	ast.KindForKeyword:   true,
	ast.KindWhileKeyword: true,
	ast.KindWithKeyword:  true,
}

func expectsOperand(token ast.Kind, previous ast.Kind) bool {
	if previous == ast.KindDotToken || previous == ast.KindQuestionDotToken {
		return false
	}
	if regexPrefixes[token] {
		return true
	}
	return token >= ast.KindFirstBinaryOperator &&
		token <= ast.KindLastBinaryOperator &&
		token != ast.KindPlusPlusToken &&
		token != ast.KindMinusMinusToken
}

const defaultBracePasses = 4

// TemplateBraceBudgetError is thrown (panicked) when template expression analysis exceeds its processing budget.
type TemplateBraceBudgetError struct{}

func (e *TemplateBraceBudgetError) Error() string {
	return "Template expression analysis exceeded its processing budget."
}

func scanToken(tokenScanner *scanner.Scanner, canReadRegex bool, consumeWork func(work int)) ast.Kind {
	token := tokenScanner.Scan()
	if !canReadRegex || (token != ast.KindSlashToken && token != ast.KindSlashEqualsToken) {
		return token
	}
	afterSlash := tokenScanner.TokenEnd()
	regex := tokenScanner.ReScanSlashToken()
	if tokenScanner.TokenFlags()&ast.TokenFlagsUnterminated == 0 {
		return regex
	}
	if consumeWork != nil {
		consumeWork(tokenScanner.TokenEnd() - afterSlash)
	}
	tokenScanner.ResetTokenState(afterSlash)
	return token
}

func isDirectiveToken(text string, from int, tokenScanner *scanner.Scanner, previous ast.Kind) bool {
	return (tokenScanner.TokenStart() == from && charAt(text, from) == '#') ||
		(previous == ast.KindAtToken && charAt(text, from) == '@')
}

// SvelteBraceEnd is svelteBraceEnd: the offset of the interpolation's closing brace. The scanner skips JavaScript
// comments and parses regex literals. Pass len(text) for the TS default `end` and nil for an absent consumeWork.
func SvelteBraceEnd(text string, open int, end int, consumeWork func(work int)) int {
	return scanExpressionEnd(text, open, end, consumeWork, nil)
}

// angularConditionEnd records inner pairs too so malformed Angular conditions cannot force a second pass over the same
// text.
func angularConditionEnd(text string, open int, end int, pairs map[int]int) int {
	parentheses := []int{open}
	closeOffset := scanExpressionEnd(text, open, end, nil, func(token ast.Kind, tokenScanner *scanner.Scanner) bool {
		if token == ast.KindOpenParenToken {
			parentheses = append(parentheses, tokenScanner.TokenStart())
		}
		if token != ast.KindCloseParenToken {
			return false
		}
		if len(parentheses) == 0 {
			return false
		}
		start := parentheses[len(parentheses)-1]
		parentheses = parentheses[:len(parentheses)-1]
		pairs[start] = tokenScanner.TokenEnd()
		return start == open
	})
	if closeOffset == -1 {
		return end
	}
	return closeOffset + 1
}

func scanExpressionEnd(
	text string,
	open int,
	end int,
	consumeWork func(work int),
	closesCondition func(token ast.Kind, tokenScanner *scanner.Scanner) bool,
) int {
	localWorkLeft := (end - open) * defaultBracePasses
	trackWork := consumeWork
	if trackWork == nil {
		trackWork = func(work int) {
			localWorkLeft -= work
			if localWorkLeft < 0 {
				panic(&TemplateBraceBudgetError{})
			}
		}
	}
	from := open + 1
	for from < end {
		isSpace, width := isJavaScriptSpace(text, from)
		if !isSpace {
			break
		}
		from += width
	}
	if closesCondition == nil {
		if blockEnd := blockCloseEnd(text, from); blockEnd != -1 && blockEnd <= end {
			trackWork(blockEnd - open)
			return blockEnd - 1
		}
	}
	// The scanner reads the region [from, end): the text past `end` is cut off, and offsets stay those of the file.
	tokenScanner := scanner.NewScanner()
	tokenScanner.SetText(text[:end])
	tokenScanner.ResetTokenState(from)
	var templateDepths []int
	var statementParentheses []bool
	depth := 1
	previous := ast.KindUnknown
	canReadRegex := true
	startsStatementHeader := false
	cursor := open
	for {
		token := scanToken(tokenScanner, canReadRegex, trackWork)
		if token == ast.KindEndOfFile {
			break
		}
		if token == ast.KindCloseBraceToken && len(templateDepths) > 0 && templateDepths[len(templateDepths)-1] == depth-1 {
			token = tokenScanner.ReScanTemplateToken(false)
			if token == ast.KindTemplateTail {
				templateDepths = templateDepths[:len(templateDepths)-1]
				depth--
			}
		} else if token == ast.KindTemplateHead {
			templateDepths = append(templateDepths, depth)
			depth++
		} else if token == ast.KindOpenBraceToken {
			depth++
		} else if token == ast.KindCloseBraceToken {
			depth--
		}
		after := tokenScanner.TokenEnd()
		trackWork(after - cursor)
		cursor = after
		if closesCondition != nil {
			if closesCondition(token, tokenScanner) {
				return tokenScanner.TokenStart()
			}
		} else if depth == 0 {
			return tokenScanner.TokenStart()
		}
		if token == ast.KindOpenParenToken {
			statementParentheses = append(statementParentheses, startsStatementHeader)
		}
		closesHeader := false
		if token == ast.KindCloseParenToken && len(statementParentheses) > 0 {
			closesHeader = statementParentheses[len(statementParentheses)-1]
			statementParentheses = statementParentheses[:len(statementParentheses)-1]
		}
		startsStatementHeader = statementHeaders[token] && previous != ast.KindDotToken && previous != ast.KindQuestionDotToken
		// A `!` where no operand is expected is a TypeScript non-null assertion, so a `/` after it divides.
		isNonNullAssertion := token == ast.KindExclamationToken && !canReadRegex
		canReadRegex = !isNonNullAssertion &&
			(closesHeader || expectsOperand(token, previous) || isDirectiveToken(text, from, tokenScanner, previous))
		previous = token
	}
	trackWork(end - cursor)
	return -1
}
