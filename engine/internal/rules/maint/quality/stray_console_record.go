package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const jsonRecordReason = "This call prints one JSON record that carries its own event name, level or timestamp: a structured log line, not free text."

// `console.log(JSON.stringify({ level: "info", id }))` is written to be read by a program. An object that only
// wraps values (`{ result: data }`) is how a variable gets dumped while debugging, and an indent argument
// formats for a person, so both stay reported.
func printsJSONRecord(hoisted hoistedBindingCache, node *ast.Node) bool {
	arguments := tsx.Arguments(node)
	if len(arguments) != 1 {
		return false
	}
	serialization := tsx.Unreparse(arguments[0])
	if !ast.IsCallExpression(serialization) || len(tsx.Arguments(serialization)) != 1 {
		return false
	}
	callee := tsx.Unreparse(serialization.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "stringify" {
		return false
	}
	owner := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(owner) || owner.Text() != "JSON" || hasLocalBinding(hoisted, node, "JSON", nil) {
		return false
	}
	record := tsx.Unreparse(tsx.Arguments(serialization)[0])
	return ast.IsObjectLiteralExpression(record) && slices.ContainsFunc(record.Properties(), stampsLogRecord)
}

// The fields that name a record when the author writes their value out, as `event: "upload"` does.
var recordNameFields = []string{"event", "type", "logType", "msg", "message", "level", "severity", "kind"}

func stampsLogRecord(property *ast.Node) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	name := property.Name()
	if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
		return false
	}
	if name.Text() == "timestamp" {
		return true
	}
	value := property.Initializer()
	return slices.Contains(recordNameFields, name.Text()) && ast.IsStringLiteral(value) && value.Text() != ""
}
