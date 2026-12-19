// Port of lib/performance/orm/sql-statement-text.ts.
package ormresolverssql

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
)

// `WITH recent AS , archived AS MATERIALIZED ` once the parenthesized bodies are dropped.
var cteList = jsre.MustCompile(`^with\s+(?:recursive\s+)?(?:(?:[\w$]+|"[\w$]+"|"")\s+as\s+(?:not\s+)?(?:materialized\s+)?,?\s*)+`, "i")

// The text outside parentheses, with parenthesized text replaced by spaces at the same offsets; false when
// the parentheses do not balance. Offsets are UTF-16 units, as in the TypeScript.
func outsideParentheses(sql string) (string, bool) {
	depth := 0
	outside := make([]byte, 0, len(sql))
	for _, character := range sql {
		if character == '(' {
			depth++
		}
		if character == ')' {
			depth--
			if depth < 0 {
				return "", false
			}
		}
		if depth > 0 || character == ')' {
			outside = append(outside, ' ')
			if character > 0xFFFF {
				outside = append(outside, ' ')
			}
		} else {
			outside = append(outside, string(character)...)
		}
	}
	if depth == 0 {
		return string(outside), true
	}
	return "", false
}

// MainStatement: `WITH recent AS (SELECT ...) DELETE FROM t WHERE id IN (...)` -> `DELETE FROM t WHERE id IN`: a
// WHERE or LIMIT in a subquery or a CTE body does not filter the main statement. Expects text
// already passed through `sqlCode`. The second result is false where the TypeScript returns undefined.
func MainStatement(code string, keepParentheses bool) (string, bool) {
	statement := jskit.Trim(code)
	outside, balanced := outsideParentheses(statement)
	if !balanced {
		return "", false
	}
	cteLength := 0
	if match := cteList.Exec(outside); match != nil {
		cteLength = jskit.Length(match.Groups[0])
	}
	selected := outside
	if keepParentheses {
		selected = statement
	}
	return jskit.Trim(jskit.SliceFrom(selected, cteLength)), true
}

// SqlCodeWithIdentifiers is sqlCodeWithIdentifiers of sql-statement-text.ts.
func SqlCodeWithIdentifiers(sql string, mysql bool) string {
	return requestsql.StripSqlCommentsAndLiterals(sql, mysql, true, mysql)
}
