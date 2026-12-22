// Port of lib/performance/query-loops/manifest-metadata.ts.
package collections

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Never mutated after initialisation.
var galleryOrScreenshotPaths = jsre.MustCompile(`(?:GalleryImage|Screenshot)Paths$`, "")
var manifestPlanField = jsre.MustCompile(`^(?:updates|inserts|rowsToUpdate|rowsToInsert)$`, "")
var translationPlan = jsre.MustCompilePredicate(`Translation.*Plan$`, `Translation(?:(?!Translation).)*Plan$`, "")

// A manifest describes one package. Distinguish its display metadata from the
// arbitrary application records that the same installation code may also sync.
func manifestInput(value *ast.Node, typeChecker *checker.Checker) bool {
	if value.Kind != ast.KindIdentifier {
		return false
	}
	var binding *ast.Node
	if symbol := sharedmisc.SymbolOf(value, typeChecker); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil || binding.Kind != ast.KindBindingElement ||
		binding.AsBindingElement().PropertyName != nil || binding.Initializer() != nil {
		return false
	}
	parameter := binding.Parent.Parent
	if parameter.Kind != ast.KindParameter {
		return false
	}
	parameterType := tsx.DeclaredType(parameter)
	if parameterType == nil || parameterType.Kind != ast.KindTypeLiteral {
		return false
	}
	var field *ast.Node
	for _, member := range parameterType.AsTypeLiteralNode().Members.Nodes {
		name := member.Name()
		if name != nil && name.Kind == ast.KindIdentifier && name.Text() == value.Text() {
			field = member
			break
		}
	}
	if field == nil || field.Kind != ast.KindPropertySignature || field.Type() == nil {
		return false
	}
	fieldType := field.Type()
	types := []*ast.Node{fieldType}
	if fieldType.Kind == ast.KindUnionType {
		types = nil
		for _, member := range fieldType.AsUnionTypeNode().Types.Nodes {
			if member.Kind != ast.KindUndefinedKeyword {
				types = append(types, member)
			}
		}
	}
	return len(types) == 1 &&
		types[0].Kind == ast.KindTypeReference &&
		types[0].AsTypeReferenceNode().TypeName.Kind == ast.KindIdentifier &&
		strings.HasSuffix(types[0].AsTypeReferenceNode().TypeName.Text(), "Manifest")
}

// WalksManifestMetadata takes an optional items expression (nil for undefined).
func WalksManifestMetadata(items *ast.Node, typeChecker *checker.Checker) bool {
	if items == nil {
		return false
	}
	if items.Kind == ast.KindCallExpression {
		arguments := tsx.Arguments(items)
		return items.Expression().Kind == ast.KindIdentifier &&
			galleryOrScreenshotPaths.Test(items.Expression().Text()) &&
			len(arguments) == 1 &&
			manifestInput(arguments[0], typeChecker)
	}
	if items.Kind != ast.KindIdentifier {
		return false
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(items); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil || binding.Kind != ast.KindBindingElement ||
		binding.Initializer() != nil || binding.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	field := binding.AsBindingElement().PropertyName
	if field == nil {
		field = binding.Name()
	}
	if field.Kind != ast.KindIdentifier || !manifestPlanField.Test(field.Text()) {
		return false
	}
	declaration := binding.Parent.Parent
	if declaration.Kind != ast.KindVariableDeclaration ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	plan := declaration.Initializer()
	if plan == nil ||
		plan.Kind != ast.KindCallExpression ||
		plan.Expression().Kind != ast.KindIdentifier ||
		!translationPlan.Test(plan.Expression().Text()) ||
		len(tsx.Arguments(plan)) != 1 {
		return false
	}
	input := tsx.Arguments(plan)[0]
	if input.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	properties := input.AsObjectLiteralExpression().Properties.Nodes
	for _, property := range properties {
		if property.Kind != ast.KindShorthandPropertyAssignment ||
			(property.Name().Text() != "translations" && property.Name().Text() != "existingRows") {
			return false
		}
	}
	for _, property := range properties {
		if property.Kind == ast.KindShorthandPropertyAssignment &&
			property.Name().Text() == "translations" &&
			manifestInput(property.Name(), typeChecker) {
			return true
		}
	}
	return false
}
