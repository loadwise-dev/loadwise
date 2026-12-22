// Port of lib/security/scope/knex-raw-sql.ts.
package scopedrizzle

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

var sqlQuotedParts = jsre.MustCompile(`--[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:\\[\s\S]|""|[^"\\])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1`, "g")
var standardQuotedParts = jsre.MustCompile(`--[^\r\n]*|#(?:>>?|-)|#(?=(?:\s|\/\*(?:(?!\*\/)[\s\S])*\*\/)*(?:[+~-]\s*)?(?:[0-9]|'[+-]?[0-9]+'|\?|:[a-zA-Z_]\w*\b|\(|[\p{L}_][\p{L}\p{N}_$.]*\s*(?:[<>=+\-*/&|^#(]|\b(?:AND|OR|IS|IN|BETWEEN)\b)))|#[^\r\n]*|\/\*[\s\S]*?\*\/|\b[Ee]'(?:\\[\s\S]|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1`, "gu")
var hashLeftOperand = jsre.MustCompile(`[\p{L}\p{M}\p{N}_$)\]'"]$`, "u")
var executableBodyVersion = jsre.MustCompile(`^[0-9]{5,6}`, "")
var escapedStringStart = jsre.MustCompile(`^e?'`, "i")
var doubleQuotedIdentifier = jsre.MustCompile(`^"(?:[^"]|"")*"$`, "")
var rawXorLeftKeyword = jsre.MustCompile(`^(?:AND|NOT|IS|IN|LIKE)$`, "")
var rawOperandStart = jsre.MustCompile(`^[?(+!~-]$`, "")
var rawNumberStart = jsre.MustCompile(`^[0-9]`, "")

// executableBody returns ok false for undefined.
func executableBody(part string) (string, bool) {
	prefix := 0
	if strings.HasPrefix(part, "/*M!") {
		prefix = 4
	} else if strings.HasPrefix(part, "/*!") {
		prefix = 3
	}
	if prefix == 0 {
		return "", false
	}
	body := ""
	if end := len(part) - 2; end > prefix {
		body = part[prefix:end]
	}
	return " " + executableBodyVersion.Replace(body, func(match *jsre.Match) string { return "" }) + " ", true
}

func rawTokens(sqlText string) []model.MysqlToken {
	code := sqlQuotedParts.ReplaceClosable(sqlText, func(match *jsre.Match) string {
		part := match.Groups[0]
		if delimiter, _ := match.Group(1); delimiter != "" {
			return " "
		}
		if body, ok := executableBody(part); ok {
			return body
		}
		return part
	}, jsre.BlockComment('&'), jsre.EscapedQuote('\'', '@', false), jsre.EscapedQuote('"', '@', false))
	return sql.TokenizeRange(code, 0, len(code))
}

// lastRawCharacter is the last character of sql[start:end] that is not white space: the byte offset of its first byte,
// where the TypeScript gives the offset of its last UTF-16 unit. ok is false for undefined.
func lastRawCharacter(sqlText string, start int, end int) (index int, ok bool) {
	for end > start {
		character, size := utf8.DecodeLastRuneInString(sqlText[start:end])
		if !jskit.IsWhitespace(character) {
			return end - size, true
		}
		end -= size
	}
	return 0, false
}

func standardRawSql(sqlText string) string {
	previousEnd := 0
	previousOperand := -1
	return standardQuotedParts.ReplaceClosable(sqlText, func(match *jsre.Match) string {
		part := match.Groups[0]
		delimiter, _ := match.Group(1)
		offset := match.Index
		if operand, found := lastRawCharacter(sqlText, previousEnd, offset); found {
			previousOperand = operand
		}
		previousEnd = offset + len(part)
		if strings.HasPrefix(part, "--") || strings.HasPrefix(part, "/*") {
			if body, ok := executableBody(part); ok {
				return body
			}
			return " "
		}
		// The test only reads the last character, so the operand character stands for the two units of the TypeScript.
		left := ""
		if previousOperand >= 0 {
			_, size := utf8.DecodeRuneInString(sqlText[previousOperand:])
			left = sqlText[previousOperand : previousOperand+size]
		}
		_, lastSize := utf8.DecodeLastRuneInString(sqlText[:previousEnd])
		previousOperand = previousEnd - lastSize
		if delimiter != "" || escapedStringStart.Test(part) {
			return " "
		}
		if part == "#>" || part == "#>>" || part == "#-" {
			return ">"
		}
		if part == "#" && hashLeftOperand.Test(left) {
			return "^"
		}
		// Preserve the quote boundary without interpreting backslashed names as schema identifiers.
		if strings.HasPrefix(part, `"`) {
			return strings.ReplaceAll(part, `\`, "!")
		}
		return part
	}, jsre.BlockComment('&'), jsre.EscapedStringPrefix('x'))
}

func incompleteStandardQuote(token model.MysqlToken) bool {
	return token.Type == model.MysqlTokenTypeString && (strings.HasPrefix(token.Value, "'") || !doubleQuotedIdentifier.Test(token.Value))
}

func rawTokenizations(sqlText string) [][]model.MysqlToken {
	primary := rawTokens(sqlText)
	// Knex builders need not expose the client. Inspect ordinary PostgreSQL-style quotes as a possible interpretation.
	if !strings.Contains(sqlText, `\'`) && !strings.Contains(sqlText, `\"`) && !strings.Contains(sqlText, "#") {
		return [][]model.MysqlToken{primary}
	}
	standard := standardRawSql(sqlText)
	alternative := sql.TokenizeRange(standard, 0, len(standard))
	// Complete single-quoted strings were masked. Double-quoted identifiers must also close.
	if someOf(alternative, incompleteStandardQuote) {
		return [][]model.MysqlToken{primary}
	}
	return [][]model.MysqlToken{primary, alternative}
}

// topLevelRawDisjunction: known is false where the TypeScript returns undefined.
func topLevelRawDisjunction(tokens []model.MysqlToken) (disjunction bool, known bool) {
	depth := 0
	hasDisjunction := false
	for index, token := range tokens {
		if token.Type == model.MysqlTokenTypePunct && token.Value == "(" {
			depth++
		}
		if token.Type == model.MysqlTokenTypePunct && token.Value == ")" {
			depth--
		}
		if depth < 0 {
			return hasDisjunction, hasDisjunction
		}
		if depth != 0 {
			continue
		}
		next := tokenAt(tokens, index+1)
		if token.Type == model.MysqlTokenTypeWord && (token.Upper == "OR" || token.Upper == "UNION") {
			hasDisjunction = true
		}
		if isRawXor(token, tokenAt(tokens, index-1), next, tokenAt(tokens, index+2)) {
			hasDisjunction = true
		}
		if token.Type == model.MysqlTokenTypePunct && token.Value == "|" && next != nil && next.Value == "|" && token.End == next.Start {
			hasDisjunction = true
		}
	}
	if hasDisjunction {
		return true, true
	}
	return false, depth == 0
}

func isRawXor(token model.MysqlToken, previous *model.MysqlToken, next *model.MysqlToken, following *model.MysqlToken) bool {
	if token.Type != model.MysqlTokenTypeWord || token.Upper != "XOR" || previous == nil || next == nil {
		return false
	}
	// In other dialects XOR can be a column name or a function.
	var hasLeft bool
	if previous.Type == model.MysqlTokenTypePunct {
		hasLeft = previous.Value == ")" || previous.Value == "?"
	} else {
		hasLeft = !rawXorLeftKeyword.Test(previous.Upper)
	}
	return hasLeft && startsRawOperand(*next, following)
}

func startsRawOperand(token model.MysqlToken, following *model.MysqlToken) bool {
	if token.Type != model.MysqlTokenTypePunct {
		return true
	}
	if token.Value == ":" {
		return isWordToken(following)
	}
	if token.Value == "." {
		return following != nil && token.End == following.Start && rawNumberStart.Test(following.Value)
	}
	return rawOperandStart.Test(token.Value)
}

func hasRawScopeDisjunction(sqlText string) bool {
	variants := rawTokenizations(sqlText)
	allUndefined := true
	for _, tokens := range variants {
		disjunction, known := topLevelRawDisjunction(tokens)
		if known && disjunction {
			return true
		}
		if known {
			allUndefined = false
		}
	}
	return allUndefined
}

func rawJoinedTables(sqlText string) []string {
	tables := jskit.NewSet[string]()
	for _, tokens := range rawTokenizations(sqlText) {
		for _, table := range rawJoinedTableNames(tokens) {
			tables.Add(table)
		}
	}
	return tables.Values()
}
