package quality

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	// With more logic than one member in five, the class can still be split along it.
	simplePerOtherMember = 4
	// A few long members can hold as much work as a wide class, so the simple ones also have to fill two thirds of it.
	simplePerOtherLine = 2
)

// simpleMembers are the members of a class that hold no logic of their own.
type simpleMembers struct {
	valueCount, valueLines int
	// Members that pass one call on, by the object they call. Forwarding to several objects is several
	// responsibilities, so only the object with the most members counts.
	forwardCount, forwardLines map[string]int
}

// simpleMembersContext explains a wide class that consists of accessors, contract stubs or a wrapper around one object.
func simpleMembersContext(source *ast.SourceFile, classNode *ast.Node, count int) string {
	members := simpleMembers{forwardCount: map[string]int{}, forwardLines: map[string]int{}}
	for _, member := range classNode.Members() {
		if (ast.IsMethodDeclaration(member) || ast.IsGetAccessorDeclaration(member) || ast.IsSetAccessorDeclaration(member)) && member.Body() != nil {
			members.add(source, member)
		}
	}
	receiver := ""
	for candidate, forwards := range members.forwardCount {
		if forwards > members.forwardCount[receiver] || forwards == members.forwardCount[receiver] && candidate < receiver {
			receiver = candidate
		}
	}
	simple := members.valueCount + members.forwardCount[receiver]
	if simple < simplePerOtherMember*(count-simple) {
		return ""
	}
	simpleLines, classLines := members.valueLines+members.forwardLines[receiver], linesOfCode(source, classNode)
	if simpleLines < simplePerOtherLine*(classLines-simpleLines) {
		return ""
	}
	return strconv.Itoa(simple) + " of these members only read or store one value, throw, or pass the call on to the same object. They take " +
		strconv.Itoa(simpleLines) + " of the " + strconv.Itoa(classLines) + " lines of this class."
}

func (members *simpleMembers) add(source *ast.SourceFile, member *ast.Node) {
	statements := tsx.Statements(member.Body())
	if len(statements) != 1 {
		return
	}
	statement := statements[0]
	if ast.IsThrowStatement(statement) {
		if isPlainFailure(statement.Expression()) {
			members.addValue(source, member)
		}
		return
	}
	// A decorated method can be an endpoint, which can move to another controller as it is.
	if len(member.Decorators()) != 0 {
		return
	}
	if receiver := forwardReceiver(source, member, statement); receiver != "" {
		members.forwardCount[receiver]++
		members.forwardLines[receiver] += linesOfCode(source, member)
	} else if usesOneValue(statement) {
		members.addValue(source, member)
	}
}

func (members *simpleMembers) addValue(source *ast.SourceFile, member *ast.Node) {
	members.valueCount++
	members.valueLines += linesOfCode(source, member)
}

// forwardReceiver is `this.store` for `load(id) { return this.store.load(id); }`, or "". A method that calls one of
// another name, such as `this.http.post('/users', user)`, is an operation of its own and can move to another class; an
// accessor is one property either way.
func forwardReceiver(source *ast.SourceFile, member *ast.Node, statement *ast.Node) string {
	if !ast.IsReturnStatement(statement) && !ast.IsExpressionStatement(statement) || statement.Expression() == nil {
		return ""
	}
	call := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	if ast.IsAwaitExpression(call) {
		call = ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	}
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || !allPlainValues(tsx.Arguments(call)) {
		return ""
	}
	if ast.IsMethodDeclaration(member) && (!ast.IsIdentifier(member.Name()) || member.Name().Text() != call.Expression().Name().Text()) {
		return ""
	}
	receiver := call.Expression().Expression()
	if !isPlainValue(receiver) {
		return ""
	}
	return tsx.Text(source, receiver)
}

// usesOneValue is `return this.name` or `this.name = name`.
func usesOneValue(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) {
		return statement.Expression() != nil && isPlainValue(statement.Expression())
	}
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return false
	}
	assignment := statement.Expression().AsBinaryExpression()
	return assignment.OperatorToken.Kind == ast.KindEqualsToken && isPlainValue(assignment.Left) && isPlainValue(assignment.Right)
}

// isPlainFailure is `throw 'text'` or `throw new Error('text')`.
func isPlainFailure(thrown *ast.Node) bool {
	if !ast.IsNewExpression(thrown) {
		return isPlainValue(thrown)
	}
	return ast.IsIdentifier(thrown.Expression()) && allPlainValues(tsx.Arguments(thrown))
}

func allPlainValues(values []*ast.Node) bool {
	for _, value := range values {
		if ast.IsSpreadElement(value) {
			value = value.Expression()
		}
		if !isPlainValue(value) {
			return false
		}
	}
	return true
}

// isPlainValue is a literal, a name or a chain of property reads.
func isPlainValue(node *ast.Node) bool {
	node = ast.SkipOuterExpressions(node, ast.OEKAll)
	for ast.IsPropertyAccessExpression(node) {
		node = ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	}
	switch node.Kind {
	case ast.KindIdentifier, ast.KindThisKeyword, ast.KindSuperKeyword, ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindNumericLiteral, ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	}
	return false
}
