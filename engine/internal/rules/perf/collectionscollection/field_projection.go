// Port of lib/performance/collections/field-projection.ts.
package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TypeORM accepts a column list or a column selection object. Both describe one
// upsert target, independent of how many entities the outer map processes.
func arrayChoice(value *ast.Node, typeChecker *checker.Checker, selector *ast.Node) *ast.Node {
	if !ast.IsIdentifier(value) {
		return nil
	}
	var choice *ast.Node
	if selector != nil {
		choice = sharedmisc.ConstInitializer(value, typeChecker)
		declaration := astkit.ValueDeclaration(value, typeChecker)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return nil
		}
		for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(value).AsNode(), typeChecker) {
			if use.Pos() < selector.Pos() || use.End() > selector.End() {
				return nil
			}
		}
	} else if source := collections.UnchangedConstant(value, typeChecker); source != nil {
		choice = tsx.Unreparse(source.Binding.Initializer())
	}
	if choice == nil || !ast.IsConditionalExpression(choice) {
		return nil
	}
	candidate := tsx.Unreparse(choice.AsConditionalExpression().WhenTrue)
	if !ast.IsIdentifier(candidate) {
		return nil
	}
	test := tsx.Unreparse(choice.AsConditionalExpression().Condition)
	if !ast.IsCallExpression(test) || tsx.Text(ast.GetSourceFileOfNode(test), tsx.Unreparse(test.Expression())) != "Array.isArray" || metadataFirstArgument(test) == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(candidate)
	if symbol != nil && symbol == typeChecker.GetSymbolAtLocation(metadataFirstArgument(test)) {
		return choice
	}
	return nil
}

func projectsConflictPaths(call, input *ast.Node, typeChecker *checker.Checker) bool {
	result := core.FirstOrNil(call.TypeArguments())
	if result == nil || !ast.IsTypeReferenceNode(result) {
		return false
	}
	model := coresyntaxast.ResolveImportedBinding(result.AsTypeReferenceNode().TypeName, typeChecker, nil)
	if model == nil || model.Module != "typeorm" || model.Exported == nil || *model.Exported != "FindOptionsWhere" {
		return false
	}
	names := arrayChoice(input, typeChecker, nil)
	if names == nil {
		return false
	}
	keys := collections.EnumeratedArgument(tsx.Unreparse(names.AsConditionalExpression().WhenFalse), typeChecker)
	candidate := tsx.Unreparse(names.AsConditionalExpression().WhenTrue)
	if keys == nil || typeChecker.GetSymbolAtLocation(keys) != typeChecker.GetSymbolAtLocation(candidate) {
		return false
	}
	paths := arrayChoice(candidate, typeChecker, names)
	return paths != nil && comesFromConflictOptions(paths, typeChecker)
}

func comesFromConflictOptions(paths *ast.Node, typeChecker *checker.Checker) bool {
	selection := ast.SkipOuterExpressions(paths.AsConditionalExpression().WhenFalse, ast.OEKAll)
	if ast.IsBinaryExpression(selection) && selection.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
		alternate := tsx.Unreparse(selection.AsBinaryExpression().Right)
		if ast.IsArrayLiteralExpression(alternate) && len(alternate.Elements()) == 0 {
			selection = tsx.Unreparse(selection.AsBinaryExpression().Left)
		}
	}
	if !ast.IsPropertyAccessExpression(selection) || selection.Name().Text() != "conflictPaths" {
		return false
	}
	parameter := typeChecker.GetSymbolAtLocation(tsx.Unreparse(paths.AsConditionalExpression().WhenTrue))
	if parameter == nil || parameter != typeChecker.GetSymbolAtLocation(tsx.Unreparse(selection.Expression())) {
		return false
	}
	declaration := parameter.ValueDeclaration
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || tsx.DeclaredType(declaration) == nil || !ast.IsUnionTypeNode(tsx.DeclaredType(declaration)) {
		return false
	}
	if collections.MayChangeBefore(parameter, tsx.Parent(declaration), paths.Pos(), typeChecker) {
		return false
	}
	for _, part := range tsx.DeclaredType(declaration).AsUnionTypeNode().Types.Nodes {
		if !ast.IsTypeReferenceNode(part) {
			continue
		}
		binding := coresyntaxast.ResolveImportedBinding(part.AsTypeReferenceNode().TypeName, typeChecker, nil)
		if binding != nil && binding.Exported != nil && *binding.Exported == "UpsertOptions" &&
			(binding.Module == "typeorm" || binding.Module == "typeorm/repository/UpsertOptions") {
			return true
		}
	}
	return false
}

func projectionTypeAlias(symbol *ast.Symbol) *ast.Node {
	if symbol != nil {
		for _, declaration := range symbol.Declarations {
			if ast.IsTypeAliasDeclaration(declaration) {
				return declaration
			}
		}
	}
	return nil
}

// A filtered key alias keeps K or discards it with never. Arbitrary indexed values (T['id'])
// and mappings which produce new strings do not describe the source's own fields.
func filteredKeys(typ *checker.Type, typeChecker *checker.Checker) bool {
	if !coresyntaxast.HasBitFlag(typ.Flags(), checker.TypeFlagsIndexedAccess) {
		return false
	}
	declaration := projectionTypeAlias(typ.Alias().Symbol())
	if declaration == nil || !ast.IsIndexedAccessTypeNode(declaration.Type()) {
		return false
	}
	mapping := declaration.Type().AsIndexedAccessTypeNode().ObjectType
	if !ast.IsMappedTypeNode(mapping) || mapping.Type() == nil || !ast.IsConditionalTypeNode(mapping.Type()) {
		return false
	}
	condition := mapping.Type().AsConditionalTypeNode()
	parameter := mapping.AsMappedTypeNode().TypeParameter
	return condition.FalseType.Kind == ast.KindNeverKeyword && ast.IsTypeReferenceNode(condition.TrueType) &&
		ast.IsIdentifier(condition.TrueType.AsTypeReferenceNode().TypeName) &&
		condition.TrueType.AsTypeReferenceNode().TypeName.Text() == parameter.Name().Text() &&
		selectsKeys(parameter.AsTypeParameterDeclaration().Constraint, typeChecker, 0)
}

func selectsKeys(typ *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if typ == nil || depth >= collections.MaxBoundDepth {
		return false
	}
	if ast.IsTypeOperatorNode(typ) {
		return typ.AsTypeOperatorNode().Operator == ast.KindKeyOfKeyword
	}
	if !ast.IsTypeReferenceNode(typ) || !ast.IsIdentifier(typ.AsTypeReferenceNode().TypeName) {
		return false
	}
	name := typ.AsTypeReferenceNode().TypeName
	if name.Text() == "Extract" {
		return selectsKeys(core.FirstOrNil(typ.TypeArguments()), typeChecker, depth+1)
	}
	alias := projectionTypeAlias(typeChecker.GetSymbolAtLocation(name))
	return alias != nil && selectsKeys(alias.Type(), typeChecker, depth+1)
}

func projectsKeys(typ *checker.Type, typeChecker *checker.Checker) bool {
	return coresyntaxast.HasBitFlag(typ.Flags(), checker.TypeFlagsIndex) || filteredKeys(typ, typeChecker)
}

// With unresolved workspace imports, keyof an imported metadata type may
// collapse to string | number | symbol. Retain the declared key source.
func declaredKeys(input *ast.Node, typeChecker *checker.Checker) (typ, source *ast.Node) {
	if !ast.IsIdentifier(input) {
		return nil, nil
	}
	declaration := astkit.ValueDeclaration(input, typeChecker)
	if declaration == nil {
		return nil, nil
	}
	if ast.IsVariableDeclaration(declaration) {
		keys := tsx.Unreparse(declaration.Initializer())
		if keys != nil && ast.IsAsExpression(keys) && coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
			expression := tsx.Unreparse(keys.Expression())
			source = collections.EnumeratedArgument(expression, typeChecker)
			if source != nil && ast.IsCallExpression(expression) && ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) &&
				tsx.Unreparse(expression.Expression()).Name().Text() == "keys" {
				return keys.Type(), source
			}
		}
	}
	return parameterFieldType(input, typeChecker), nil
}

func parameterFieldType(input *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(input) {
		return nil
	}
	declaration := astkit.ValueDeclaration(input, typeChecker)
	if declaration == nil || !ast.IsBindingElement(declaration) || declaration.AsBindingElement().PropertyName != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return nil
	}
	parameter := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsParameterDeclaration(parameter) || tsx.DeclaredType(parameter) == nil || !ast.IsTypeLiteralNode(tsx.DeclaredType(parameter)) {
		return nil
	}
	for _, member := range tsx.DeclaredType(parameter).Members() {
		if member.Name() != nil && ast.IsIdentifier(member.Name()) && member.Name().Text() == input.Text() {
			if ast.IsPropertySignatureDeclaration(member) {
				return tsx.DeclaredType(member)
			}
			break
		}
	}
	return nil
}

var metadataOwnerPattern = jsre.MustCompile(`^(?:Metadata[A-Z]\w*|\w*Metadata|\w*EntityMaps)$`, "")

func projectsMetadata(call, input, key, value *ast.Node, typeChecker *checker.Checker) bool {
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || !ast.IsIdentifier(key) || astkit.ValueDeclaration(key, typeChecker) != core.ElementOrNil(tsx.Parameters(callback), 1) {
		return false
	}
	keys, source := declaredKeys(input, typeChecker)
	if keys == nil || !ast.IsArrayTypeNode(keys) {
		return false
	}
	element := keys.AsArrayTypeNode().ElementType
	if !ast.IsParenthesizedTypeNode(element) || !ast.IsTypeOperatorNode(element.Type()) ||
		element.Type().AsTypeOperatorNode().Operator != ast.KindKeyOfKeyword {
		return false
	}
	owner := element.Type().Type()
	if !ast.IsTypeReferenceNode(owner) || !ast.IsIdentifier(owner.AsTypeReferenceNode().TypeName) ||
		!metadataOwnerPattern.Test(owner.AsTypeReferenceNode().TypeName.Text()) {
		return false
	}
	field := value
	if ast.IsPropertyAccessExpression(value) {
		field = tsx.Unreparse(value.Expression())
	}
	read := fieldRead(field, typeChecker, 0)
	if read == nil || !sameName(tsx.Unreparse(read.AsElementAccessExpression().ArgumentExpression), key) {
		return false
	}
	receiver := tsx.Unreparse(read.Expression())
	if len(typeChecker.GetIndexInfosOfType(typeChecker.GetTypeAtLocation(receiver))) > 0 {
		return false
	}
	if source != nil {
		return ast.IsIdentifier(source) && ast.IsIdentifier(receiver) && typeChecker.GetSymbolAtLocation(receiver) == typeChecker.GetSymbolAtLocation(source)
	}
	typ := parameterFieldType(receiver, typeChecker)
	return typ != nil && ast.IsTypeReferenceNode(typ) && ast.IsIdentifier(typ.AsTypeReferenceNode().TypeName) &&
		typ.AsTypeReferenceNode().TypeName.Text() == owner.AsTypeReferenceNode().TypeName.Text()
}

// Follow the value through local transforms such as serialize(normalize(source[key])).
func fieldRead(value *ast.Node, typeChecker *checker.Checker, depth int) *ast.Node {
	if depth >= collections.MaxBoundDepth {
		return nil
	}
	current := ast.SkipOuterExpressions(value, ast.OEKAll)
	if ast.IsElementAccessExpression(current) {
		return current
	}
	if ast.IsCallExpression(current) && len(tsx.Arguments(current)) > 0 {
		return fieldRead(metadataFirstArgument(current), typeChecker, depth+1)
	}
	if !ast.IsIdentifier(current) {
		return nil
	}
	binding := astkit.ValueDeclaration(current, typeChecker)
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil {
		return nil
	}
	if coresyntaxast.HasBitFlag(tsx.Parent(binding).Flags, ast.NodeFlagsConst) {
		return fieldRead(tsx.Unreparse(binding.Initializer()), typeChecker, depth+1)
	}
	return nil
}

func projectsObject(read, seed *ast.Node, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(read.Expression())
	source := typeChecker.GetTypeAtLocation(receiver)
	if !coresyntaxast.HasBitFlag(source.Flags(), checker.TypeFlagsTypeParameter) && !coresyntaxast.HasBitFlag(source.Flags(), checker.TypeFlagsIndexedAccess) {
		return false
	}
	if len(typeChecker.GetIndexInfosOfType(source)) > 0 {
		return false
	}
	// An unresolved T[K] can still be instantiated with a runtime dictionary.
	if coresyntaxast.HasBitFlag(source.Flags(), checker.TypeFlagsIndexedAccess) &&
		(!collections.ListsProperties(source) || len(typeChecker.GetPropertiesOfType(source)) == 0) {
		return false
	}
	initial := ast.SkipOuterExpressions(seed, ast.OEKAll)
	if ast.IsObjectLiteralExpression(initial) {
		return len(initial.Properties()) == 0
	}
	if !ast.IsConditionalExpression(initial) || !ast.IsIdentifier(receiver) {
		return false
	}
	empty := ast.SkipOuterExpressions(initial.AsConditionalExpression().WhenTrue, ast.OEKAll)
	alternate := tsx.Unreparse(initial.AsConditionalExpression().WhenFalse)
	return ast.IsObjectLiteralExpression(empty) && len(empty.Properties()) == 0 && ast.IsIdentifier(alternate) &&
		typeChecker.GetSymbolAtLocation(alternate) == typeChecker.GetSymbolAtLocation(receiver)
}
