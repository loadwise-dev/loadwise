package maint

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var hasLowercase = regexp.MustCompile(`[a-z]`)

// upperFirst is `part[0].toUpperCase() + part.slice(1)`: a character outside the BMP starts with a lone surrogate,
// which stays as it is.
func upperFirst(part string) string {
	first, size := utf8.DecodeRuneInString(part)
	if first > 0xFFFF {
		return part
	}
	return jskit.ToUpperCase(part[:size]) + part[size:]
}

// pascal is `items`, `ITEM_KEYS` or `item_keys` as a capitalized part of a camelCase name.
func pascal(word string) string {
	var parts []string
	if hasLowercase.MatchString(word) && !strings.Contains(word, "_") {
		parts = []string{word}
	} else {
		for _, part := range strings.Split(jskit.ToLowerCase(word), "_") {
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	var out strings.Builder
	for _, part := range parts {
		out.WriteString(upperFirst(part))
	}
	return out.String()
}

var receiverMethods = map[string]bool{
	"get": true, "has": true, "includes": true, "some": true, "every": true, "find": true, "at": true, "indexOf": true,
	"filter": true, "map": true, "slice": true, "entries": true, "values": true, "keys": true, "flat": true,
	"flatMap": true, "sort": true, "reverse": true, "concat": true, "from": true, "toSorted": true, "toReversed": true,
}

// withoutAccessorVerb is `.replace(/^(get|find|list|load|fetch)(?=[A-Z])/, ”)`.
func withoutAccessorVerb(name string) string {
	for _, verb := range []string{"get", "find", "list", "load", "fetch"} {
		if strings.HasPrefix(name, verb) && len(name) > len(verb) && name[len(verb)] >= 'A' && name[len(verb)] <= 'Z' {
			return name[len(verb):]
		}
	}
	return name
}

// subjectName is the noun a loop or condition is about.
func subjectName(expression *ast.Node) (string, bool) {
	expression = tsx.Unreparse(expression)
	if expression == nil {
		return "", false
	}
	switch expression.Kind {
	case ast.KindIdentifier:
		return expression.Text(), true
	case ast.KindPropertyAccessExpression:
		name := expression.Name().Text()
		if name == "length" || name == "size" {
			return subjectName(expression.Expression())
		}
		return name, true
	case ast.KindCallExpression:
		callee := tsx.Unreparse(expression.Expression())
		if callee.Kind == ast.KindPropertyAccessExpression {
			receiver := tsx.Unreparse(callee.Expression())
			// Static helpers such as Object.entries(items) or Array.from(items) are about their argument.
			staticHelper := ast.IsIdentifier(receiver) && receiver.Text() != "" && receiver.Text()[0] >= 'A' && receiver.Text()[0] <= 'Z'
			if arguments := expression.Arguments(); staticHelper && len(arguments) > 0 {
				return subjectName(arguments[0])
			}
			if receiverMethods[callee.Name().Text()] {
				return subjectName(receiver)
			}
		}
		name, ok := subjectName(callee)
		if !ok {
			return "", false
		}
		return withoutAccessorVerb(name), true
	case ast.KindParenthesizedExpression, ast.KindNonNullExpression, ast.KindAsExpression, ast.KindElementAccessExpression:
		return subjectName(expression.Expression())
	case ast.KindPrefixUnaryExpression:
		return subjectName(expression.AsPrefixUnaryExpression().Operand)
	case ast.KindBinaryExpression:
		if name, ok := subjectName(expression.AsBinaryExpression().Left); ok {
			return name, true
		}
		return subjectName(expression.AsBinaryExpression().Right)
	case ast.KindTypeOfExpression:
		return subjectName(expression.Expression())
	}
	return "", false
}

// firstCallName is the first call the statement makes, as the action a try block attempts.
func firstCallName(statement *ast.Node) (string, bool) {
	name, found := "", false
	forOwnNodes(statement, func(node *ast.Node) bool {
		if name != "" {
			return false
		}
		if node.Kind == ast.KindCallExpression {
			name, found = subjectName(node.Expression())
		}
		return true
	})
	return name, found && name != ""
}

func assertionCall(expression *ast.Node) bool {
	expression = tsx.Unreparse(expression)
	if expression.Kind != ast.KindCallExpression {
		return false
	}
	callee := tsx.Unreparse(expression.Expression())
	if ast.IsIdentifier(callee) {
		return strings.HasPrefix(callee.Text(), "assert")
	}
	if callee.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return (ast.IsIdentifier(receiver) && receiver.Text() == "assert") || strings.HasPrefix(callee.Name().Text(), "assert")
}

// onlyValidates: every path ends in a throw or an assertion call.
func onlyValidates(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindThrowStatement:
		return true
	case ast.KindExpressionStatement:
		return assertionCall(statement.Expression())
	case ast.KindBlock:
		statements := tsx.Statements(statement)
		if len(statements) == 0 {
			return false
		}
		for _, child := range statements {
			if !onlyValidates(child) {
				return false
			}
		}
		return true
	case ast.KindIfStatement:
		ifStatement := statement.AsIfStatement()
		return onlyValidates(ifStatement.ThenStatement) && (ifStatement.ElseStatement == nil || onlyValidates(ifStatement.ElseStatement))
	}
	if ast.IsIterationStatement(statement, false) {
		return onlyValidates(statement.Statement())
	}
	return false
}

// withoutBooleanPrefix is `.replace(/^(?:is|has)(?=[A-Z])/, ”)`.
func withoutBooleanPrefix(name string) string {
	for _, prefix := range []string{"is", "has"} {
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix) && name[len(prefix)] >= 'A' && name[len(prefix)] <= 'Z' {
			return name[len(prefix):]
		}
	}
	return name
}

func describedName(statement *ast.Node) (string, bool) {
	verb := ""
	if onlyValidates(statement) {
		verb = "assert"
	}
	orVerb := func(fallback string) string {
		if verb != "" {
			return verb
		}
		return fallback
	}
	switch statement.Kind {
	case ast.KindForOfStatement, ast.KindForInStatement:
		subject, ok := subjectName(statement.Expression())
		if !ok || subject == "" {
			return "", false
		}
		return orVerb("process") + pascal(subject), true
	case ast.KindForStatement, ast.KindWhileStatement, ast.KindDoStatement:
		var condition *ast.Node
		if statement.Kind == ast.KindForStatement {
			condition = statement.AsForStatement().Condition
		} else {
			condition = statement.Expression()
		}
		// `i < items.length` is about items, not the counter.
		subject, ok := "", false
		if condition != nil && ast.IsBinaryExpression(tsx.Unreparse(condition)) {
			subject, ok = subjectName(tsx.Unreparse(condition).AsBinaryExpression().Right)
		}
		if !ok {
			subject, ok = subjectName(condition)
		}
		if !ok || subject == "" {
			return "", false
		}
		return orVerb("process") + pascal(subject), true
	case ast.KindIfStatement, ast.KindSwitchStatement:
		subject, ok := subjectName(statement.Expression())
		if !ok {
			return "", false
		}
		subject = withoutBooleanPrefix(subject)
		if subject == "" {
			return "", false
		}
		return orVerb("handle") + pascal(subject), true
	case ast.KindTryStatement:
		action, ok := firstCallName(statement.AsTryStatement().TryBlock)
		if !ok {
			return "", false
		}
		return "try" + pascal(action), true
	}
	return "", false
}

var plainIdentifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// helperName is a descriptive name that nothing in the file already uses.
func helperName(statement *ast.Node, source *ast.SourceFile) (string, bool) {
	base, ok := describedName(statement)
	if !ok || base == "" || !plainIdentifier.MatchString(base) {
		return "", false
	}
	if !nameUsed(source.AsNode(), base) {
		return base, true
	}
	return "", false
}

// builderName is `buildSeen` for the collection `seen`, when nothing in the file uses that name.
func builderName(variable *freeVariable, source *ast.SourceFile) (string, bool) {
	name := "build" + pascal(variable.symbol.Name)
	if !nameUsed(source.AsNode(), name) {
		return name, true
	}
	return "", false
}

func hasProperty(typeChecker *checker.Checker, t *checker.Type, name string) bool {
	for _, property := range typeChecker.GetPropertiesOfType(t) {
		if property.Name == name {
			return true
		}
	}
	return false
}

// clauseMayDeclare: a type of the heritage clause declares the member, or is unresolved.
func clauseMayDeclare(clause *ast.Node, name string, typeChecker *checker.Checker) bool {
	for _, heritage := range clause.AsHeritageClause().Types.Nodes {
		heritageType := typeChecker.GetTypeAtLocation(heritage)
		if heritageType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
			return true
		}
		if hasProperty(typeChecker, heritageType, name) {
			return true
		}
	}
	return false
}

// memberNameTaken: a new method `name` would clash with a member the class declares or inherits, or one an
// implemented interface declares. An unresolved base may define any name.
func memberNameTaken(classNode *ast.Node, name string, typeChecker *checker.Checker) bool {
	if clauses := classNode.ClassLikeData().HeritageClauses; clauses != nil {
		for _, clause := range clauses.Nodes {
			// typescript-go reparses JSDoc @implements/@augments into synthetic heritage clauses; TypeScript's
			// classNode.heritageClauses holds only syntactic extends/implements clauses.
			if clause.LoadFlags()&ast.NodeFlagsReparsed != 0 {
				continue
			}
			if clauseMayDeclare(clause, name, typeChecker) {
				return true
			}
		}
	}
	var symbol *ast.Symbol
	if classNode.Name() != nil {
		symbol = typeChecker.GetSymbolAtLocation(classNode.Name())
	} else {
		symbol = classNode.Symbol()
	}
	if symbol == nil {
		return true
	}
	return hasProperty(typeChecker, typeChecker.GetDeclaredTypeOfSymbol(symbol), name) ||
		hasProperty(typeChecker, typeChecker.GetTypeOfSymbol(symbol), name)
}
