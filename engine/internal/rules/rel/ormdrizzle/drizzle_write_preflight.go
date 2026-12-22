// Port of lib/performance/orm/drizzle-write-preflight.ts.

package ormdrizzle

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// drizzleWritePreflightFieldValues is `FieldValues` of drizzle-write-preflight.ts: column name to the identifier that
// supplies its value. Only its size and membership are read, so a Go map does.
type drizzleWritePreflightFieldValues = map[string]string

// existenceCheckOf is the TS `ExistenceCheck`.
type existenceCheckOf struct {
	binding string
	call    *ast.Node
}

// preflightSite is an awaited write statement preceded by an existence check and the guard that throws on it.
type preflightSite struct {
	statement *ast.Node
	block     *ast.Node
	position  int
	check     existenceCheckOf
}

func PreflightDigest(read *ast.Node, write *ast.Node) string {
	text := ast.GetSourceFileOfNode(read).Text()
	digest := sha256.Sum256([]byte(text[read.Pos():write.End()]))
	return hex.EncodeToString(digest[:])
}

// existenceCheck is false where TypeScript returns undefined.
func existenceCheck(statement *ast.Node) (existenceCheckOf, bool) {
	if !ast.IsVariableStatement(statement) {
		return existenceCheckOf{}, false
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return existenceCheckOf{}, false
	}
	name, initializer := declarations[0].Name(), declarations[0].Initializer()
	if !ast.IsArrayBindingPattern(name) || len(name.Elements()) != 1 || initializer == nil || !ast.IsAwaitExpression(initializer) {
		return existenceCheckOf{}, false
	}
	binding := name.Elements()[0]
	if !ast.IsBindingElement(binding) || !ast.IsIdentifier(binding.Name()) || binding.Initializer() != nil ||
		binding.AsBindingElement().DotDotDotToken != nil {
		return existenceCheckOf{}, false
	}
	if call := tsx.Unreparse(initializer.Expression()); ast.IsCallExpression(call) {
		return existenceCheckOf{binding: binding.Name().Text(), call: call}, true
	}
	return existenceCheckOf{}, false
}

func containsBinding(node *ast.Node, binding string) bool {
	return (ast.IsIdentifier(node) && node.Text() == binding) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return containsBinding(child, binding) })
}

func throwsOnExistence(guard *ast.Node, binding string, operation string) bool {
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ElseStatement != nil {
		return false
	}
	branch := guard.AsIfStatement().ThenStatement
	if ast.IsBlock(branch) && len(tsx.Statements(branch)) == 1 {
		branch = tsx.Statements(branch)[0]
	}
	if !ast.IsThrowStatement(branch) || containsBinding(branch, binding) {
		return false
	}
	condition := guard.Expression()
	if operation == "delete" {
		if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
			return false
		}
		condition = condition.AsPrefixUnaryExpression().Operand
	}
	return ast.IsIdentifier(condition) && condition.Text() == binding
}

// predicateFields accepts equality on the declared table's columns and plain identifier values only; nil where
// TypeScript returns undefined.
func predicateFields(predicate *ast.Node, table *model.SchemaTable, context *rule.Context) drizzleWritePreflightFieldValues {
	if predicate == nil || !ast.IsCallExpression(predicate) {
		return nil
	}
	predicateCallee := tsx.Unreparse(predicate.Expression())
	terms := []*ast.Node{predicate}
	if symbol := perfanalysis.ResolvedSymbol(predicateCallee, context.Checker); symbol != nil && symbol.Name == "and" &&
		perfanalysis.DeclaredInPackage(context.FS(), predicateCallee, context.Checker, []string{"drizzle-orm"}) {
		terms = tsx.Arguments(predicate)
	}
	fields := drizzleWritePreflightFieldValues{}
	for _, term := range terms {
		if !ast.IsCallExpression(term) || len(tsx.Arguments(term)) != 2 {
			return nil
		}
		termCallee := tsx.Unreparse(term.Expression())
		if symbol := perfanalysis.ResolvedSymbol(termCallee, context.Checker); symbol == nil || symbol.Name != "eq" ||
			!perfanalysis.DeclaredInPackage(context.FS(), termCallee, context.Checker, []string{"drizzle-orm"}) {
			return nil
		}
		field, value := tsx.Arguments(term)[0], tsx.Arguments(term)[1]
		column := schemadrizzle.DrizzleColumn(field, context.Checker)
		if column == nil || column.Table != table || !ast.IsIdentifier(value) {
			return nil
		}
		if _, known := fields[column.Column]; known {
			return nil
		}
		fields[column.Column] = value.Text()
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// insertedFields is nil where TypeScript returns undefined.
func insertedFields(object *ast.Node, key drizzleWritePreflightFieldValues) drizzleWritePreflightFieldValues {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	fields := drizzleWritePreflightFieldValues{}
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name, ok := perfanalysis.PropertyName(property)
		if !ok {
			return nil
		}
		if _, known := fields[name]; known {
			return nil
		}
		var value *ast.Node
		if ast.IsPropertyAssignment(property) {
			value = skipOuterExpressions(property.Initializer())
		} else {
			value = property.Name()
		}
		// Computing another column can reassign a key before the insert reads it.
		if _, isKey := key[name]; !isKey {
			if len(fields) == len(key) ||
				ast.IsIdentifier(value) ||
				ast.IsLiteralExpression(value) ||
				value.Kind == ast.KindTrueKeyword ||
				value.Kind == ast.KindFalseKeyword ||
				value.Kind == ast.KindNullKeyword {
				continue
			}
			return nil
		}
		if !ast.IsIdentifier(value) {
			return nil
		}
		fields[name] = value.Text()
	}
	return fields
}

func sameDatabase(left *ast.Node, right *ast.Node) bool {
	if ast.IsIdentifier(left) && ast.IsIdentifier(right) {
		return left.Text() == right.Text()
	}
	return ast.IsPropertyAccessExpression(left) &&
		ast.IsPropertyAccessExpression(right) &&
		left.Expression().Kind == ast.KindThisKeyword &&
		right.Expression().Kind == ast.KindThisKeyword &&
		left.Name().Text() == right.Name().Text()
}

func plainPredicate(call *ast.Node) bool {
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) || call.QuestionDotToken() != nil {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		isPlain := ast.IsIdentifier(argument) ||
			(ast.IsPropertyAccessExpression(argument) && ast.IsIdentifier(tsx.Unreparse(argument.Expression())) && argument.QuestionDotToken() == nil) ||
			(ast.IsCallExpression(argument) && plainPredicate(argument))
		if !isPlain {
			return false
		}
	}
	return true
}

func hasExactUniqueIndex(table *model.SchemaTable, fields drizzleWritePreflightFieldValues) bool {
	for _, index := range table.Indexes {
		if !index.Unique || index.Predicate != "" || len(index.Keys) != len(fields) {
			continue
		}
		matches := true
		for _, key := range index.Keys {
			if _, known := fields[key.Column]; key.Column == "" || !known {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func isMysql2Receiver(receiver *ast.Node, context *rule.Context) bool {
	receiverType := context.Checker.GetTypeAtLocation(receiver)
	members := []*checker.Type{receiverType}
	if receiverType.Flags()&checker.TypeFlagsIntersection != 0 {
		if types := receiverType.Types(); types != nil {
			members = types
		}
	}
	getter := false
	if ast.IsPropertyAccessExpression(receiver) {
		if symbol := perfanalysis.ResolvedSymbol(receiver.Name(), context.Checker); symbol != nil {
			for _, declaration := range symbol.Declarations {
				getter = getter || ast.IsGetAccessorDeclaration(declaration)
			}
		}
	}
	if getter {
		return false
	}
	for _, member := range members {
		if perfanalysis.TypeFromPackage(member, []string{"drizzle-orm/mysql2"}, []string{"MySql2Database", "MySql2Transaction"}) {
			return true
		}
	}
	return false
}

// findPreflightSite is nil where TypeScript returns undefined.
func findPreflightSite(call *ast.Node) *preflightSite {
	awaited := tsx.Parent(call)
	if !ast.IsAwaitExpression(awaited) || !ast.IsExpressionStatement(tsx.Parent(awaited)) {
		return nil
	}
	statement := tsx.Parent(awaited)
	block := tsx.Parent(statement)
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsBlock(block) || !ast.IsPropertyAccessExpression(callee) ||
		(callee.Name().Text() != "where" && callee.Name().Text() != "values") {
		return nil
	}
	statements := tsx.Statements(block)
	position := -1
	for index, candidate := range statements {
		if candidate == statement {
			position = index
			break
		}
	}
	if position < 2 || !ast.IsIfStatement(statements[position-1]) {
		return nil
	}
	check, ok := existenceCheck(statements[position-2])
	if !ok {
		return nil
	}
	return &preflightSite{statement: statement, block: block, position: position, check: check}
}

func isGuardedWrite(write *model.DrizzleQuery, site *preflightSite) bool {
	operation := write.Root.Text()
	if operation != "delete" && operation != "insert" {
		return false
	}
	expectedStep := "values"
	if operation == "delete" {
		expectedStep = "where"
	}
	return len(write.Steps) == 1 &&
		write.Steps[0].Name == expectedStep &&
		throwsOnExistence(tsx.Statements(site.block)[site.position-1], site.check.binding, operation)
}

// isSingleRowRead: the check must be `select().from(table).where(...).limit(1)` on the same database as the write.
func isSingleRowRead(read *model.DrizzleQuery, write *model.DrizzleQuery, context *rule.Context) bool {
	if read.Root.Text() != "select" || len(tsx.Arguments(tsx.Parent(tsx.Parent(read.Root)))) != 0 {
		return false
	}
	names := ""
	for index, step := range read.Steps {
		if index > 0 {
			names += "."
		}
		names += step.Name
	}
	if names != "limit.where.from" {
		return false
	}
	limit := tsx.Arguments(read.Steps[0].Call)
	return len(limit) > 0 && context.NodeText(limit[0]) == "1" &&
		sameDatabase(tsx.Parent(read.Root).Expression(), tsx.Parent(write.Root).Expression())
}

func unusedAfterWrite(site *preflightSite) bool {
	for _, later := range tsx.Statements(site.block)[site.position+1:] {
		if containsBinding(later, site.check.binding) {
			return false
		}
	}
	return true
}

func sameFieldValues(readFields drizzleWritePreflightFieldValues, writeFields drizzleWritePreflightFieldValues) bool {
	if len(writeFields) != len(readFields) {
		return false
	}
	for field, value := range readFields {
		if writeValue, known := writeFields[field]; !known || writeValue != value {
			return false
		}
	}
	return true
}

// mysql2DeleteDetails: only a delete by plain predicates on a mysql2 database can be fixed by its digest; nil where
// TypeScript returns undefined.
func mysql2DeleteDetails(read *model.DrizzleQuery, write *model.DrizzleQuery, site *preflightSite, context *rule.Context) *rule.Object {
	readTable := astkit.RawArgument(read.Steps[2].Call, 0)
	writeTable := astkit.RawArgument(tsx.Parent(tsx.Parent(write.Root)), 0)
	argument := astkit.RawArgument(write.Steps[0].Call, 0)
	if write.Root.Text() != "delete" ||
		!ast.IsIdentifier(readTable) ||
		!ast.IsIdentifier(writeTable) ||
		!plainPredicate(astkit.RawArgument(read.Steps[1].Call, 0)) ||
		!plainPredicate(argument) ||
		!isMysql2Receiver(tsx.Parent(write.Root).Expression(), context) {
		return nil
	}
	statements := tsx.Statements(site.block)
	return rule.NewObject().Set("mysql2DeletePreflight", PreflightDigest(statements[site.position-2], site.statement))
}

func CheckWritePreflight(call *ast.Node, context *rule.Context) {
	site := findPreflightSite(call)
	if site == nil {
		return
	}
	write := requestsequelize.ExecutedQueryIn(context.FS(), call, context.Checker)
	if write == nil || !isGuardedWrite(write, site) {
		return
	}
	operation := write.Root.Text()
	read := requestsequelize.ExecutedQueryIn(context.FS(), site.check.call, context.Checker)
	if read == nil || !isSingleRowRead(read, write, context) {
		return
	}
	readTable := astkit.RawArgument(read.Steps[2].Call, 0)
	writeTable := astkit.RawArgument(tsx.Parent(tsx.Parent(write.Root)), 0)
	if readTable == nil || writeTable == nil {
		return
	}
	table := schemadrizzle.DrizzleTable(readTable, context.Checker)
	if table == nil || table != schemadrizzle.DrizzleTable(writeTable, context.Checker) {
		return
	}
	readFields := predicateFields(astkit.RawArgument(read.Steps[1].Call, 0), table, context)
	if readFields == nil || !hasExactUniqueIndex(table, readFields) {
		return
	}
	argument := astkit.RawArgument(write.Steps[0].Call, 0)
	var writeFields drizzleWritePreflightFieldValues
	if operation == "insert" {
		writeFields = insertedFields(argument, readFields)
	} else {
		writeFields = predicateFields(argument, table, context)
	}
	if writeFields == nil || !sameFieldValues(readFields, writeFields) || !unusedAfterWrite(site) {
		return
	}
	advice := "Another request can delete the row after the check. Consider testing the delete result for a missing row and preserving the existing error."
	if operation == "insert" {
		advice = "Another request can insert the same unique key after the check. Consider inserting directly and translating only a violation of the matching unique constraint."
	}
	context.Report(
		read.Root,
		"drizzle-write-preflight",
		"A separate existence check before the "+operation+" adds a round trip. "+advice,
		"",
		mysql2DeleteDetails(read, write, site, context),
	)
}
