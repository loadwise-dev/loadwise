// Port of lib/performance/types/statement-range.ts.
package model

// StatementRange is the character range of one SQL statement inside its file text.
type StatementRange struct {
	Start int
	End   int
}
