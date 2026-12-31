// Character range type of an SQL statement.
package model

// StatementRange is the character range of one SQL statement inside its file text.
type StatementRange struct {
	Start int
	End   int
}
