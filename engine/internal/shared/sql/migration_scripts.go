package sql

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// COPY input consists of raw rows, not SQL. Quotes and semicolons in those
// rows must never be interpreted by the statement splitter.
func copyFromStdin(header string) bool {
	if len(header) < len("COPY") || !strings.EqualFold(header[:len("COPY")], "COPY") {
		return false
	}
	word, end, _ := wordAt(header, 0)
	index := pgParserSkipTrivia(header, end, len(header))
	if len(word) != len("COPY") || index == len(header) || header[index] == '(' {
		return false // COPY (query) TO ... cannot take input.
	}
	for index < len(header) {
		if skipped := skipOpaqueUnit(header, index); skipped != -1 {
			index = skipped
			continue
		}
		word, end, ok := wordAt(header, index)
		if !ok {
			index++
			continue
		}
		index = end
		if strings.EqualFold(word, "from") {
			index = pgParserSkipTrivia(header, index, len(header))
			if index < len(header) {
				source, _, _ := wordAt(header, index)
				return strings.EqualFold(source, "stdin")
			}
		}
	}
	return false
}

func skipCopyRows(text string, index int) int {
	for index < len(text) {
		end := system.SkipLineComment(text, index)
		if strings.TrimSuffix(text[index:end], "\r") == `\.` {
			return end
		}
		index = end + 1
	}
	return len(text)
}

// neverExecutedVersion is above every server version. mariadb-dump writes its sandbox line in such a comment to keep
// servers from running it.
const neverExecutedVersion = "999999"

// executableCommentBody is where the SQL of the comment at index starts, past the optional server version, or -1 for an
// ordinary comment. MariaDB alone runs the `/*M!` form.
func executableCommentBody(text string, index int) int {
	body := index + len("/*")
	if strings.HasPrefix(text[body:], "M") {
		body++
	}
	if !strings.HasPrefix(text[body:], "!") {
		return -1
	}
	body++
	version := body
	for body < len(text) && text[body] >= '0' && text[body] <= '9' {
		body++
	}
	if text[version:body] == neverExecutedVersion {
		return -1
	}
	return body
}

// Preserve byte positions by blanking only the executable comment markers and
// optional server version. Quoted strings and ordinary comments stay opaque.
func mysqlExecutableComments(text string) string {
	if !strings.Contains(text, "/*!") && !strings.Contains(text, "/*M!") {
		return text
	}
	result := []byte(text)
	for index := 0; index < len(text); {
		switch {
		case isLineCommentStart(text, index):
			index = system.SkipLineComment(text, index)
		case strings.HasPrefix(text[index:], "/*"):
			end := skipBlockComment(text, index)
			if body := executableCommentBody(text, index); body >= 0 && body <= end-2 && strings.HasSuffix(text[index:end], "*/") {
				for marker := index; marker < body; marker++ {
					result[marker] = ' '
				}
				result[end-2], result[end-1] = ' ', ' '
			}
			index = end
		case text[index] == '\'' || text[index] == '"' || text[index] == '`':
			index = skipQuoted(text, index, text[index])
		default:
			index++
		}
	}
	return string(result)
}
