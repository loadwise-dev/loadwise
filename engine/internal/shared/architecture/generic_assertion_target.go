// Port of lib/maintainability/quality/generic-assertion-target.ts.
package architecture

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
)

// Inner declarations come first, so a shadowing type parameter wins over an outer one with the same name.
func enclosingTypeParameters(node *ast.Node) map[string]*ast.Node {
	parameters := map[string]*ast.Node{}
	for ancestor := node.Parent; ancestor != nil; ancestor = ancestor.Parent {
		if !ast.IsFunctionLike(ancestor) && !ast.IsClassLike(ancestor) && !ast.IsInterfaceDeclaration(ancestor) {
			continue
		}
		for _, parameter := range ancestor.TypeParameters() {
			if _, known := parameters[parameter.Name().Text()]; !known {
				parameters[parameter.Name().Text()] = parameter
			}
		}
	}
	return parameters
}

func mentionsTypeParameter(typeNode *ast.Node, typeParameterNames map[string]*ast.Node) bool {
	if len(typeParameterNames) == 0 {
		return false
	}
	found := false
	maintanalysis.WalkNodes(typeNode, func(node *ast.Node) {
		if ast.IsTypeReferenceNode(node) && ast.IsIdentifier(node.AsTypeReferenceNode().TypeName) {
			if _, named := typeParameterNames[node.AsTypeReferenceNode().TypeName.Text()]; named {
				found = true
			}
		}
	})
	return found
}

// The checker resolves `(unknown)` and aliases of unknown/any to the intrinsic types themselves. An unresolved name
// (an import, since the file is checked alone) becomes the separate error type, so it still counts as a constraint.
func hasMeaningfulConstraint(isolatedChecker *checker.Checker, parameter *ast.Node) bool {
	constraint := parameter.AsTypeParameterDeclaration().Constraint
	if constraint == nil {
		return false
	}
	constraintType := isolatedChecker.GetTypeFromTypeNode(constraint)
	return constraintType != isolatedChecker.GetUnknownType() && constraintType != isolatedChecker.GetAnyType()
}

func isBareConstrainedTypeParameter(isolatedChecker *checker.Checker, typeNode *ast.Node, parameters map[string]*ast.Node) bool {
	if !ast.IsTypeReferenceNode(typeNode) || typeNode.AsTypeReferenceNode().TypeArguments != nil || !ast.IsIdentifier(typeNode.AsTypeReferenceNode().TypeName) {
		return false
	}
	parameter, found := parameters[typeNode.AsTypeReferenceNode().TypeName.Text()]
	return found && hasMeaningfulConstraint(isolatedChecker, parameter)
}

func assertedValue(node *ast.Node) *ast.Node {
	value := node.Expression()
	for ast.IsParenthesizedExpression(value) || ast.IsAsExpression(value) || ast.IsTypeAssertion(value) {
		value = value.Expression()
	}
	return value
}

// A value whose own type is generic (another type parameter, `T[K]` and so on) cannot be cast to a different
// type parameter directly, whatever their constraints. The file is checked alone, so imported types stay
// unresolved and only locally provable generic values are recognized.
func hasGenericSourceType(isolatedChecker *checker.Checker, node *ast.Node) bool {
	sourceType := isolatedChecker.GetTypeAtLocation(assertedValue(node))
	return containsInstantiableType(sourceType)
}

func containsInstantiableType(typeToCheck *checker.Type) bool {
	if typeToCheck.Flags()&checker.TypeFlagsUnionOrIntersection != 0 {
		for _, member := range typeToCheck.Types() {
			if containsInstantiableType(member) {
				return true
			}
		}
		return false
	}
	return typeToCheck.Flags()&checker.TypeFlagsInstantiable != 0
}

// TypeScript cannot relate a value to a composite target such as `Partial<Row>`, so the double cast is the standard
// workaround there. An unconstrained bare `T` checks nothing either way. A plain `as T` to a constrained type
// parameter is checked against the constraint, so going through unknown throws that check away, unless the value is
// itself generic.
// TargetsEnclosingTypeParameter reads originalProgram(sourceFile).getTypeChecker() in the TS (isolated-program.ts
// stays in Node): the checker of the file checked alone is passed in.
// TODO(F-scan-program): the isolated single-file program's checker must come from the scan.
func TargetsEnclosingTypeParameter(isolatedChecker *checker.Checker, node *ast.Node) bool {
	if !ast.IsAsExpression(node) && !ast.IsTypeAssertion(node) {
		return false
	}
	parameters := enclosingTypeParameters(node)
	assertedType := node.Type()
	if isBareConstrainedTypeParameter(isolatedChecker, assertedType, parameters) {
		return hasGenericSourceType(isolatedChecker, node)
	}
	return mentionsTypeParameter(assertedType, parameters)
}
