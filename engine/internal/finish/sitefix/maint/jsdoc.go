package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// documentedSignature reports whether the function or one of its parameters has JSDoc comments or tags.
func documentedSignature(fn *ast.Node) bool {
	if hasJSDocCommentsAndTags(fn) {
		return true
	}
	for _, parameter := range tsx.Parameters(fn) {
		if hasJSDocCommentsAndTags(parameter) {
			return true
		}
	}
	return false
}

func jsDocOf(node *ast.Node) []*ast.Node {
	if node == nil {
		return nil
	}
	return node.JSDoc(nil)
}

// hasJSDocCommentsAndTags is `ts.getJSDocCommentsAndTags(hostNode).length > 0`. The @param tags a parameter adds come
// from the function's own comments, which the function's check has already counted.
func hasJSDocCommentsAndTags(hostNode *ast.Node) bool {
	if isVariableLike(hostNode) && ownedJSDoc(hostNode, jsDocOf(hostNode.Initializer())) {
		return true
	}
	for node := hostNode; node != nil && node.Parent != nil; node = nextJSDocCommentLocation(node) {
		if ownedJSDoc(hostNode, jsDocOf(node)) {
			return true
		}
		if node.Kind == ast.KindParameter {
			return hasParameterTags(node)
		}
		if node.Kind == ast.KindTypeParameter {
			return false
		}
	}
	return false
}

// hasParameterTags is `getJSDocParameterTags(parameter).length > 0`.
func hasParameterTags(parameter *ast.Node) bool {
	fn := parameter.Parent
	var tags []*ast.Node
	collectJSDocTags(fn, &tags)
	parameters := tsx.Parameters(fn)
	index := -1
	for position, candidate := range parameters {
		if candidate == parameter {
			index = position
		}
	}
	matched := 0
	for _, tag := range tags {
		if tag.Kind != ast.KindJSDocParameterTag {
			continue
		}
		if ast.IsIdentifier(parameter.Name()) {
			if name := tag.Name(); ast.IsIdentifier(name) && name.Text() == parameter.Name().Text() {
				return true
			}
			continue
		}
		if matched == index {
			return true
		}
		matched++
	}
	return false
}

// collectJSDocTags is the tag list of getJSDocTagsWorker: every tag of getJSDocCommentsAndTags(host).
func collectJSDocTags(hostNode *ast.Node, tags *[]*ast.Node) {
	if isVariableLike(hostNode) {
		appendOwnedTags(hostNode, jsDocOf(hostNode.Initializer()), tags)
	}
	for node := hostNode; node != nil && node.Parent != nil; node = nextJSDocCommentLocation(node) {
		appendOwnedTags(hostNode, jsDocOf(node), tags)
		if node.Kind == ast.KindParameter || node.Kind == ast.KindTypeParameter {
			return
		}
	}
}

func jsDocTags(jsDoc *ast.Node) []*ast.Node {
	if list := jsDoc.AsJSDoc().Tags; list != nil {
		return list.Nodes
	}
	return nil
}

// appendOwnedTags adds the tags of filterOwnedJSDocTags: those of the last comment the host owns, and the @overload
// tags of earlier comments.
func appendOwnedTags(hostNode *ast.Node, comments []*ast.Node, tags *[]*ast.Node) {
	for index, jsDoc := range comments {
		for _, tag := range jsDocTags(jsDoc) {
			if (index == len(comments)-1 && ownsJSDocTag(hostNode, tag)) || (index < len(comments)-1 && tag.Kind == ast.KindJSDocOverloadTag) {
				*tags = append(*tags, tag)
			}
		}
	}
}

func ownedTagCount(hostNode *ast.Node, tags []*ast.Node) int {
	owned := 0
	for _, tag := range tags {
		if ownsJSDocTag(hostNode, tag) {
			owned++
		}
	}
	return owned
}

// ownedJSDoc is `filterOwnedJSDocTags(hostNode, comments).length > 0`.
func ownedJSDoc(hostNode *ast.Node, comments []*ast.Node) bool {
	for index, jsDoc := range comments {
		tags := jsDocTags(jsDoc)
		if index == len(comments)-1 {
			owned := ownedTagCount(hostNode, tags)
			// All tags owned keeps the comment itself.
			if owned == len(tags) || owned > 0 {
				return true
			}
			continue
		}
		for _, tag := range tags {
			if tag.Kind == ast.KindJSDocOverloadTag {
				return true
			}
		}
	}
	return false
}

func ownsJSDocTag(hostNode *ast.Node, tag *ast.Node) bool {
	if tag.Kind != ast.KindJSDocTypeTag && tag.Kind != ast.KindJSDocSatisfiesTag {
		return true
	}
	jsDoc := tag.Parent
	return jsDoc == nil || jsDoc.Kind != ast.KindJSDoc || jsDoc.Parent == nil ||
		jsDoc.Parent.Kind != ast.KindParenthesizedExpression || jsDoc.Parent == hostNode
}

// isVariableLike is ts.isVariableLike for the hosts that have an initializer.
func isVariableLike(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBindingElement, ast.KindEnumMember, ast.KindParameter, ast.KindPropertyAssignment,
		ast.KindPropertyDeclaration, ast.KindPropertySignature, ast.KindShorthandPropertyAssignment,
		ast.KindVariableDeclaration:
		return node.Initializer() != nil
	}
	return false
}

func singleVariableOfVariableStatement(node *ast.Node) *ast.Node {
	if node == nil || node.Kind != ast.KindVariableStatement {
		return nil
	}
	declarations := node.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 {
		return nil
	}
	return declarations[0]
}

func singleInitializerOfVariableStatementOrPropertyDeclaration(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindVariableStatement:
		if variable := singleVariableOfVariableStatement(node); variable != nil {
			return variable.Initializer()
		}
	case ast.KindPropertyDeclaration, ast.KindPropertyAssignment:
		return node.Initializer()
	}
	return nil
}

// sourceOfDefaultedAssignment approximates getSourceOfDefaultedAssignment, `a.b = a.b || value` as a statement: the
// assignment declaration kinds it requires are property assignments. Only function expressions reach it, and they
// never get a long-parameter-list fix.
func sourceOfDefaultedAssignment(node *ast.Node) bool {
	if node.Kind != ast.KindExpressionStatement || !ast.IsBinaryExpression(node.Expression()) {
		return false
	}
	assignment := node.Expression().AsBinaryExpression()
	if assignment.OperatorToken.Kind != ast.KindEqualsToken ||
		!(ast.IsPropertyAccessExpression(assignment.Left) || ast.IsElementAccessExpression(assignment.Left)) ||
		!ast.IsBinaryExpression(assignment.Right) {
		return false
	}
	operator := assignment.Right.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken
}

func isAssignmentExpression(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
		ast.IsLeftHandSideExpression(node.AsBinaryExpression().Left)
}

// nextJSDocCommentLocation is TypeScript's getNextJSDocCommentLocation (typescript-go's differs).
func nextJSDocCommentLocation(node *ast.Node) *ast.Node {
	owner := node.Parent
	if owner.Kind == ast.KindPropertyAssignment || owner.Kind == ast.KindExportAssignment ||
		owner.Kind == ast.KindPropertyDeclaration ||
		(owner.Kind == ast.KindExpressionStatement && node.Kind == ast.KindPropertyAccessExpression) ||
		owner.Kind == ast.KindReturnStatement ||
		(owner.Kind == ast.KindModuleDeclaration && owner.Body() != nil && owner.Body().Kind == ast.KindModuleDeclaration) ||
		isAssignmentExpression(node) {
		return owner
	}
	if grand := owner.Parent; grand != nil && (singleVariableOfVariableStatement(grand) == node || isAssignmentExpression(owner)) {
		return grand
	}
	if grand := owner.Parent; grand != nil && grand.Parent != nil {
		great := grand.Parent
		if singleVariableOfVariableStatement(great) != nil || singleInitializerOfVariableStatementOrPropertyDeclaration(great) == node ||
			sourceOfDefaultedAssignment(great) {
			return great
		}
	}
	return nil
}
