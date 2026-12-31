package quality

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	typescriptFile = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	// Storybook stories build throwaway props, like tests build mocks.
	storyFile     = jsre.MustCompile(`\.stories?\.[cm]?[jt]sx?$`, "i")
	wideTypeNames = map[string]bool{"Function": true, "Object": true}
	biomeIgnore   = jsre.MustCompile(`\/\/\s*biome-ignore\s+lint\/\w+\/(\w+)`, "g")
	// GraphQL Code Generator output declares these helpers; its `Scalars` map is `any` by design.
	codegenMarker                    = jsre.MustCompile(`^export type (?:InputMaybe|Exact|MakeOptional)<`, "m")
	typeEscapeHatchesGeneratedHeader = jsre.MustCompile(`\b(?:automatically generated|auto-generated|do not (?:edit|modify) (?:this file|it) by hand)\b`, "i")
	generatedHeaderCharacters        = 1024
	// Decorator and reflect-metadata APIs receive class constructors, which TypeScript's own decorator types call Function.
	metadataAPI = jsre.MustCompile(`\bReflect\.(?:get|getOwn|define|has)Metadata\b|\bSetMetadata\b`, "")
	// `target: Function`, `entityClass: Function` and `type EntityClassOrSchema = Function | ...` hold class constructors.
	classHolderName = jsre.MustCompile(`^target$|class|constructor|ctor`, "i")
)

// `any` as a type argument of these containers widens the values the code reads; for other generics it usually
// stands for "any instantiation", which `unknown` cannot replace because of variance.
var containerTypes = map[string]bool{
	"Array":         true,
	"ReadonlyArray": true,
	"Record":        true,
	"Promise":       true,
	"Map":           true,
	"Set":           true,
	"ReadonlyMap":   true,
	"ReadonlySet":   true,
	"Partial":       true,
	"Readonly":      true,
}

const (
	localReason               = "Used inside this module only, not in an exported signature or type."
	eslintReason              = "The project switched the matching lint rule off for this line."
	existentialReason         = "Used as a type argument or type parameter default, where `unknown` often fails variance checks."
	constructorFallbackReason = "The constructor helper accepts arbitrary arguments in the fallback when no constructor signature can be inferred."
	metadataReason            = "Decorator and metadata APIs take class constructors typed as `Function`."
	functionTagReason         = "A typeof tag identifies a function without specifying its parameters or return type."
)

// escapeRule is the EscapeRule union.
type escapeRule string

const (
	escapeRuleExplicitAny    escapeRule = "explicit-any"
	escapeRuleUnsafeWideType escapeRule = "unsafe-wide-type"
)

// lintRules are the typescript-eslint names and their oxlint (`typescript/`) spellings, with the Biome rule that matches
// each set.
func lintRules(ruleID escapeRule) (lint []string, biome []string) {
	if ruleID == escapeRuleExplicitAny {
		return []string{"@typescript-eslint/no-explicit-any", "typescript/no-explicit-any", "no-explicit-any"}, []string{"noExplicitAny"}
	}
	for _, name := range []string{"ban-types", "no-unsafe-function-type", "no-wrapper-object-types", "no-empty-object-type"} {
		lint = append(lint, "@typescript-eslint/"+name, "typescript/"+name)
	}
	return lint, []string{"noBannedTypes"}
}

type escape struct {
	ruleID    escapeRule
	owner     *ast.Node
	typeText  string
	typeNodes []*ast.Node
}

// A parameter or member of a function type or type literal belongs to that type, not to a declaration of its own.
func isPartOfType(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsTypeNode(node) {
		return true
	}
	if parent == nil || !ast.IsTypeNode(parent) {
		return false
	}
	return ast.IsParameterDeclaration(node) || ast.IsTypeParameterDeclaration(node) || ast.IsNamedTupleMember(node)
}

// `T extends (...args: any[]) => any` and `T extends (infer R)[] ? ...` match "any function" or "any array", which
// `unknown` cannot express because of parameter variance.
func isConstraintPosition(child *ast.Node, parent *ast.Node) bool {
	return (ast.IsTypeParameterDeclaration(parent) && parent.AsTypeParameterDeclaration().Constraint == child) ||
		(ast.IsConditionalTypeNode(parent) && parent.AsConditionalTypeNode().ExtendsType == child)
}

// Members of a type literal still sit in the constraint: `T extends { __typename: any } ? ...`.
func isInsideConstraint(typeNode *ast.Node) bool {
	for node := typeNode; tsx.Parent(node) != nil; node = tsx.Parent(node) {
		parent := tsx.Parent(node)
		if isConstraintPosition(node, parent) {
			return true
		}
		if !ast.IsTypeNode(parent) && !ast.IsTypeElement(parent) && !isPartOfType(parent) {
			return false
		}
	}
	return false
}

// The declaration or expression a wide type belongs to: one finding per signature, member, variable or cast. Nil where
// the TS returns undefined.
func ownerOf(typeNode *ast.Node) *ast.Node {
	if isInsideConstraint(typeNode) {
		return nil
	}
	node := typeNode
	for tsx.Parent(node) != nil && isPartOfType(tsx.Parent(node)) {
		if isConstraintPosition(node, tsx.Parent(node)) {
			return nil
		}
		node = tsx.Parent(node)
	}
	owner := tsx.Parent(node)
	if owner == nil || isConstraintPosition(node, owner) {
		return nil
	}
	if ast.IsParameterDeclaration(owner) || ast.IsHeritageClause(owner) || ast.IsTypeParameterDeclaration(owner) {
		return tsx.Parent(owner)
	}
	return owner
}

func isNamedNode(node *ast.Node) bool {
	return ast.IsFunctionDeclaration(node) ||
		ast.IsMethodDeclaration(node) ||
		ast.IsVariableDeclaration(node) ||
		ast.IsClassDeclaration(node) ||
		ast.IsInterfaceDeclaration(node) ||
		ast.IsTypeAliasDeclaration(node) ||
		ast.IsParameterDeclaration(node) ||
		ast.IsPropertySignatureDeclaration(node) ||
		ast.IsPropertyDeclaration(node)
}

// nameOf returns ok false where the TS returns undefined.
func nameOf(node *ast.Node) (name string, ok bool) {
	if !isNamedNode(node) {
		return "", false
	}
	nameNode := node.Name()
	if nameNode != nil && (ast.IsIdentifier(nameNode) || ast.IsPrivateIdentifier(nameNode)) {
		return nameNode.Text(), true
	}
	return "", false
}

// The body of an overloaded function only has to accept every overload, which callers never see directly.
func isOverloadImplementation(node *ast.Node) bool {
	parent := tsx.Parent(node)
	// Constructors have no name to compare, so any body-less sibling constructor is an overload.
	if ast.IsConstructorDeclaration(node) {
		return node.Body() != nil &&
			slices.ContainsFunc(parent.Members(), func(member *ast.Node) bool {
				return ast.IsConstructorDeclaration(member) && member.Body() == nil
			})
	}
	if !(ast.IsFunctionDeclaration(node) || ast.IsMethodDeclaration(node)) || node.Body() == nil {
		return false
	}
	name, ok := nameOf(node)
	if !ok {
		return false
	}
	var siblings []*ast.Node
	if ast.IsClassLike(parent) {
		siblings = parent.Members()
	} else if ast.IsBlock(parent) || ast.IsSourceFile(parent) || ast.IsModuleBlock(parent) {
		siblings = tsx.Statements(parent)
	}
	return slices.ContainsFunc(siblings, func(sibling *ast.Node) bool {
		if sibling == node || !(ast.IsFunctionDeclaration(sibling) || ast.IsMethodDeclaration(sibling)) || sibling.Body() != nil {
			return false
		}
		siblingName, siblingNamed := nameOf(sibling)
		return tsx.HasModifier(sibling, ast.KindStaticKeyword) == tsx.HasModifier(node, ast.KindStaticKeyword) &&
			siblingNamed && siblingName == name
	})
}

func exportedLocalNames(sourceFile *ast.SourceFile) map[string]bool {
	names := map[string]bool{}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportAssignment(statement) && ast.IsIdentifier(tsx.Unreparse(statement.Expression())) {
			names[tsx.Unreparse(statement.Expression()).Text()] = true
		}
		if !ast.IsExportDeclaration(statement) || statement.AsExportDeclaration().ModuleSpecifier != nil {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, specifier := range clause.Elements() {
			names[specifier.PropertyNameOrName().Text()] = true
		}
	}
	return names
}

func topLevelStatement(node *ast.Node) *ast.Node {
	if ast.IsVariableDeclaration(node) {
		return tsx.Parent(tsx.Parent(node))
	}
	return node
}

func isExported(node *ast.Node, exportedNames map[string]bool) bool {
	if ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsExport != 0 {
		return true
	}
	name, ok := nameOf(node)
	return ok && exportedNames[name] && ast.IsSourceFile(tsx.Parent(topLevelStatement(node)))
}

func isHiddenMember(node *ast.Node) bool {
	flags := ast.GetCombinedModifierFlags(node)
	return flags&(ast.ModifierFlagsPrivate|ast.ModifierFlagsProtected) != 0 ||
		(node.Name() != nil && ast.IsPrivateIdentifier(node.Name()))
}

// Exported functions, types, interfaces and the public members of exported classes form the module's surface,
// where a wide type spreads to every caller.
func isPublicSurface(node *ast.Node, exportedNames map[string]bool) bool {
	if ast.IsParameterDeclaration(node) || ast.IsHeritageClause(node) {
		return isPublicSurface(tsx.Parent(node), exportedNames)
	}
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
		return ast.IsVariableDeclaration(tsx.Parent(node)) && isPublicSurface(tsx.Parent(node), exportedNames)
	}
	if ast.IsVariableDeclaration(node) {
		return ast.IsVariableDeclarationList(tsx.Parent(node)) && isExported(node, exportedNames)
	}
	if ast.IsFunctionDeclaration(node) ||
		ast.IsClassDeclaration(node) ||
		ast.IsInterfaceDeclaration(node) ||
		ast.IsTypeAliasDeclaration(node) {
		return isExported(node, exportedNames)
	}
	if ast.IsClassElement(node) && ast.IsClassLike(tsx.Parent(node)) {
		return !isHiddenMember(node) && isPublicSurface(tsx.Parent(node), exportedNames)
	}
	if ast.IsTypeElement(node) {
		if ast.IsInterfaceDeclaration(tsx.Parent(node)) {
			return isPublicSurface(tsx.Parent(node), exportedNames)
		}
		declaration := tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool {
			return !isPartOfType(ancestor) && !ast.IsTypeElement(ancestor)
		})
		return declaration != nil && isPublicSurface(declaration, exportedNames)
	}
	return false
}

func isAssertion(node *ast.Node) bool {
	return ast.IsAsExpression(node) || ast.IsTypeAssertion(node)
}

// `value as any as T` is already reported by double-type-assertion.
func isInnerDoubleAssertion(node *ast.Node) bool {
	parent := tsx.Parent(node)
	for parent != nil && ast.IsParenthesizedExpression(parent) {
		parent = tsx.Parent(parent)
	}
	return parent != nil && isAssertion(parent)
}

// `string & {}` keeps literal autocompletion, `T | {}` and `Cond ? X : {}` mean "or no fields", and `Component<{}>`
// or `<P = {}>` say "no props"; none of them widens a value on its own.
func isIdiomaticEmptyObject(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsIntersectionTypeNode(parent) || ast.IsUnionTypeNode(parent) {
		return true
	}
	// `type ButtonProps = {}` reserves a named extension point with no fields yet.
	if ast.IsTypeAliasDeclaration(parent) {
		return true
	}
	// `({}: {}) => ...` takes no props and reads nothing from its argument.
	if ast.IsParameterDeclaration(parent) && ast.IsObjectBindingPattern(parent.Name()) && len(parent.Name().Elements()) == 0 {
		return true
	}
	if ast.IsConditionalTypeNode(parent) && parent.AsConditionalTypeNode().CheckType != node {
		return true
	}
	if ast.IsTypeParameterDeclaration(parent) && parent.AsTypeParameterDeclaration().DefaultType == node {
		return true
	}
	return (ast.IsTypeReferenceNode(parent) ||
		ast.IsTypeQueryNode(parent) ||
		ast.IsImportTypeNode(parent) ||
		ast.IsTaggedTemplateExpression(parent) ||
		ast.IsExpressionWithTypeArguments(parent) ||
		ast.IsCallExpression(parent) ||
		ast.IsNewExpression(parent) ||
		ast.IsJsxOpeningLikeElement(parent)) &&
		slices.Contains(parent.TypeArguments(), node)
}

// A file that declares or imports its own `Function` or `Object` type means that type, not the global one.
func declaresName(sourceFile *ast.SourceFile, name string) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if !ast.IsIdentifier(node) || node.Text() != name {
			return model.WalkStepContinue
		}
		parent := tsx.Parent(node)
		if ast.IsImportClause(parent) ||
			ast.IsImportSpecifier(parent) ||
			ast.IsImportEqualsDeclaration(parent) ||
			ast.IsNamespaceImport(parent) ||
			ast.IsClassDeclaration(parent) ||
			ast.IsInterfaceDeclaration(parent) ||
			ast.IsTypeAliasDeclaration(parent) ||
			ast.IsEnumDeclaration(parent) ||
			ast.IsVariableDeclaration(parent) ||
			ast.IsFunctionDeclaration(parent) {
			// Only a parent that names the node counts (`parent.name === node`).
			if parent.Name() == node {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}

// `function identity<Object>(value: Object)` names its own type parameter, not the global type.
func isBoundTypeParameter(node *ast.Node, name string) bool {
	for ancestor := tsx.Parent(node); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if !(ast.IsFunctionLike(ancestor) || ast.IsClassLike(ancestor) || ast.IsInterfaceDeclaration(ancestor) || ast.IsTypeAliasDeclaration(ancestor)) {
			continue
		}
		if slices.ContainsFunc(ancestor.TypeParameters(), func(parameter *ast.Node) bool { return parameter.Name().Text() == name }) {
			return true
		}
	}
	return false
}

// `Exclude<Entry, string | Function>` names the members it removes, so nothing is ever typed as them.
func isExcludedMember(node *ast.Node, shadowed func(name string) bool) bool {
	member := node
	for ast.IsUnionTypeNode(tsx.Parent(member)) || ast.IsParenthesizedTypeNode(tsx.Parent(member)) {
		member = tsx.Parent(member)
	}
	filter := tsx.Parent(member)
	if !ast.IsTypeReferenceNode(filter) || !ast.IsIdentifier(filter.AsTypeReferenceNode().TypeName) {
		return false
	}
	arguments := filter.TypeArguments()
	return filter.AsTypeReferenceNode().TypeName.Text() == "Exclude" && len(arguments) == 2 && arguments[1] == member && !shadowed("Exclude")
}

// wideTypeText returns ok false where the TS returns undefined.
func wideTypeText(node *ast.Node, shadowed func(name string) bool) (text string, ok bool) {
	if ast.IsTypeLiteralNode(node) {
		if len(node.Members()) == 0 && !isIdiomaticEmptyObject(node) {
			return "{}", true
		}
		return "", false
	}
	if !ast.IsTypeReferenceNode(node) || node.AsTypeReferenceNode().TypeArguments != nil || !ast.IsIdentifier(node.AsTypeReferenceNode().TypeName) {
		return "", false
	}
	name := node.AsTypeReferenceNode().TypeName.Text()
	if !wideTypeNames[name] || shadowed(name) || isBoundTypeParameter(node, name) {
		return "", false
	}
	return name, true
}

// Annotations anywhere in an overload implementation's signature, including nested type members, stay hidden from
// callers; annotations inside its body do not.
func isInOverloadImplementationSignature(typeNode *ast.Node) bool {
	for ancestor := tsx.Parent(typeNode); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if ast.IsBlock(ancestor) {
			return false
		}
		if ast.IsFunctionDeclaration(ancestor) ||
			ast.IsMethodDeclaration(ancestor) ||
			ast.IsConstructorDeclaration(ancestor) {
			return isOverloadImplementation(ancestor)
		}
	}
	return false
}

func escapeRuleOf(typeText string) escapeRule {
	if typeText == "any" {
		return escapeRuleExplicitAny
	}
	return escapeRuleUnsafeWideType
}

func isMixinConstructorRestAny(node *ast.Node, sourceFile *ast.SourceFile) bool {
	arrayType := tsx.Parent(node)
	if !ast.IsArrayTypeNode(arrayType) || arrayType.AsArrayTypeNode().ElementType != node {
		return false
	}
	parameter := tsx.Parent(arrayType)
	if !ast.IsParameterDeclaration(parameter) || parameter.AsParameterDeclaration().DotDotDotToken == nil || parameter.Type() != arrayType {
		return false
	}
	signature := tsx.Parent(parameter)
	if !ast.IsConstructorTypeNode(signature) && !ast.IsConstructSignatureDeclaration(signature) {
		return false
	}
	enclosingTypeParameter := tsx.FindAncestor(signature, ast.IsTypeParameterDeclaration)
	if enclosingTypeParameter != nil {
		constraint := enclosingTypeParameter.AsTypeParameterDeclaration().Constraint
		if constraint != nil && constraint.Pos() <= signature.Pos() && signature.End() <= constraint.End() {
			return true
		}
	}
	returnType := signature.Type()
	if returnType != nil && ast.IsTypeReferenceNode(returnType) && ast.IsIdentifier(returnType.AsTypeReferenceNode().TypeName) {
		holder := tsx.FindAncestor(signature, func(ancestor *ast.Node) bool {
			return ast.IsTypeAliasDeclaration(ancestor) || ast.IsInterfaceDeclaration(ancestor)
		})
		if holder != nil && (ast.IsTypeAliasDeclaration(holder) || ast.IsInterfaceDeclaration(holder)) {
			returnTypeName := tsx.Text(sourceFile, returnType.AsTypeReferenceNode().TypeName)
			if slices.ContainsFunc(holder.TypeParameters(), func(typeParameter *ast.Node) bool { return typeParameter.Name().Text() == returnTypeName }) {
				return true
			}
		}
	}
	return false
}

var wideTypeKinds = maintanalysis.KindsOf(ast.KindAnyKeyword, ast.KindTypeLiteral, ast.KindTypeReference)

func collectEscapes(reading *maintanalysis.SourceReading) []*escape {
	sourceFile := reading.Source
	escapes := []*escape{}
	escapeByKey := map[string]*escape{}
	shadowCache := map[string]bool{}
	shadowed := func(name string) bool {
		if _, known := shadowCache[name]; !known {
			shadowCache[name] = declaresName(sourceFile, name)
		}
		return shadowCache[name]
	}
	reading.EachNode(wideTypeKinds, func(node *ast.Node) {
		if node.Kind == ast.KindAnyKeyword && isMixinConstructorRestAny(node, sourceFile) {
			return
		}
		typeText := "any"
		if node.Kind != ast.KindAnyKeyword {
			text, ok := wideTypeText(node, shadowed)
			if !ok || isExcludedMember(node, shadowed) {
				return
			}
			typeText = text
		}
		owner := ownerOf(node)
		if owner == nil || isInOverloadImplementationSignature(node) {
			return
		}
		if isAssertion(owner) && isInnerDoubleAssertion(owner) {
			return
		}
		ruleID := escapeRuleOf(typeText)
		key := string(ruleID) + ":" + strconv.Itoa(owner.Pos()) + ":" + strconv.Itoa(owner.End())
		if known, found := escapeByKey[key]; found {
			known.typeNodes = append(known.typeNodes, node)
			return
		}
		created := &escape{ruleID: ruleID, owner: owner, typeText: typeText, typeNodes: []*ast.Node{node}}
		escapeByKey[key] = created
		escapes = append(escapes, created)
	})
	return escapes
}

func isConstructorFallback(typeNode *ast.Node) bool {
	parent := tsx.Parent(typeNode)
	if !ast.IsArrayTypeNode(parent) || !ast.IsParameterDeclaration(tsx.Parent(parent)) || tsx.Parent(parent).AsParameterDeclaration().DotDotDotToken == nil {
		return false
	}
	signature := tsx.Parent(tsx.Parent(parent))
	if !ast.IsConstructorTypeNode(signature) || signature.Type() == nil || signature.Type().Kind != ast.KindUnknownKeyword {
		return false
	}
	conditional := tsx.Parent(signature)
	if !ast.IsConditionalTypeNode(conditional) {
		return false
	}
	conditionalData := conditional.AsConditionalTypeNode()
	return conditionalData.FalseType == signature &&
		ast.IsConstructorTypeNode(conditionalData.ExtendsType) &&
		ast.IsConstructorTypeNode(conditionalData.TrueType) &&
		slices.ContainsFunc(conditionalData.ExtendsType.Parameters(), func(parameter *ast.Node) bool {
			return parameter.Type() != nil && ast.IsInferTypeNode(parameter.Type())
		})
}

func isExistentialPosition(typeNode *ast.Node) bool {
	parent := tsx.Parent(typeNode)
	if ast.IsTypeParameterDeclaration(parent) {
		return parent.AsTypeParameterDeclaration().DefaultType == typeNode
	}
	if !ast.IsTypeReferenceNode(parent) && !ast.IsExpressionWithTypeArguments(parent) {
		return false
	}
	var name *ast.Node
	if ast.IsTypeReferenceNode(parent) {
		name = parent.AsTypeReferenceNode().TypeName
	} else {
		name = tsx.Unreparse(parent.Expression())
	}
	return !(ast.IsIdentifier(name) && containerTypes[name.Text()])
}

func mapsFunctionTag(node *ast.Node) bool {
	conditional := tsx.Parent(node)
	if !ast.IsConditionalTypeNode(conditional) || conditional.AsConditionalTypeNode().TrueType != node {
		return false
	}
	tag := conditional.AsConditionalTypeNode().ExtendsType
	return ast.IsLiteralTypeNode(tag) && ast.IsStringLiteral(tag.AsLiteralTypeNode().Literal) && tag.AsLiteralTypeNode().Literal.Text() == "function"
}

func namesClassConstructor(candidate *escape) bool {
	return !slices.ContainsFunc(candidate.typeNodes, func(typeNode *ast.Node) bool {
		holder := tsx.FindAncestor(typeNode, func(ancestor *ast.Node) bool { return !ast.IsTypeNode(ancestor) })
		if holder == nil {
			return true
		}
		name, ok := nameOf(holder)
		return !(ok && classHolderName.Test(name))
	})
}

func isGeneratedSource(sourceFile *ast.SourceFile) bool {
	// text.slice(0, generatedHeaderCharacters) without measuring the whole text.
	text := sourceFile.Text()
	return typeEscapeHatchesGeneratedHeader.Test(text[:tsx.ByteOffset(text, generatedHeaderCharacters)]) ||
		codegenMarker.Test(text)
}

func lintDisabledLines(sourceFile *ast.SourceFile, ruleID escapeRule) func(line int) bool {
	lint, biome := lintRules(ruleID)
	lintDisabled := maintanalysis.EslintDisabledLines(sourceFile, lint, true)
	if !strings.Contains(sourceFile.Text(), "biome-ignore") {
		return lintDisabled
	}
	// `// biome-ignore lint/suspicious/noExplicitAny: reason` covers the line after it.
	biomeIgnored := map[int]bool{}
	for _, match := range biomeIgnore.All(sourceFile.Text()) {
		if rule, _ := match.Group(1); slices.Contains(biome, rule) {
			biomeIgnored[tsx.ECMALine(sourceFile, match.Index)+2] = true
		}
	}
	return func(line int) bool { return lintDisabled(line) || biomeIgnored[line] }
}

func lineOf(sourceFile *ast.SourceFile, node *ast.Node) int {
	return tsx.ECMALine(sourceFile, tsx.Start(sourceFile, node)) + 1
}

// contextOf returns "" where the TS returns undefined.
func contextOf(candidate *escape, sourceFile *ast.SourceFile, disabled func(line int) bool, exportedNames map[string]bool, usesMetadata func() bool) string {
	nodes := append([]*ast.Node{candidate.owner}, candidate.typeNodes...)
	if slices.ContainsFunc(nodes, func(node *ast.Node) bool { return disabled(lineOf(sourceFile, node)) }) {
		return eslintReason
	}
	if !isPublicSurface(candidate.owner, exportedNames) {
		return localReason
	}
	if candidate.ruleID == escapeRuleExplicitAny && allNodes(candidate.typeNodes, isExistentialPosition) {
		return existentialReason
	}
	if candidate.ruleID == escapeRuleExplicitAny && allNodes(candidate.typeNodes, isConstructorFallback) {
		return constructorFallbackReason
	}
	if candidate.ruleID == escapeRuleExplicitAny && isStubResult(candidate) {
		return stubResultReason
	}
	if candidate.typeText == "{}" {
		return emptyObjectContext(sourceFile, candidate.typeNodes)
	}
	if candidate.typeText == "Function" && allNodes(candidate.typeNodes, mapsFunctionTag) {
		return functionTagReason
	}
	if candidate.typeText == "Function" && (usesMetadata() || namesClassConstructor(candidate)) {
		return metadataReason
	}
	return ""
}

// allNodes is Array.prototype.every.
func allNodes(nodes []*ast.Node, test func(node *ast.Node) bool) bool {
	for _, node := range nodes {
		if !test(node) {
			return false
		}
	}
	return true
}

func isCatchVariable(node *ast.Node) bool {
	return ast.IsVariableDeclaration(node) && ast.IsCatchClause(tsx.Parent(node))
}

func escapeMessage(candidate *escape) string {
	if candidate.ruleID == escapeRuleExplicitAny && isCatchVariable(candidate.owner) {
		return "`catch (error: any)` lets the handler read any property of a thrown value, which may not be an Error at all. Use `unknown` and narrow it, for example with `error instanceof Error`."
	}
	if candidate.ruleID == escapeRuleExplicitAny {
		where := "An explicit `any`"
		if isAssertion(candidate.owner) {
			where = "Casting to `any`"
		}
		return where + " turns type checking off for this value and everything it flows into, so a wrong shape fails at runtime instead of at compile time. Name the real type, or use `unknown` and narrow it."
	}
	replacement := "`object`, `Record<string, unknown>` or the real shape"
	if candidate.typeText == "Function" {
		replacement = "a specific signature such as `(...args: unknown[]) => unknown`"
	}
	return "`" + candidate.typeText + "` as a type accepts almost any value, so the compiler cannot check what is passed in or read out. Use " + replacement + "."
}

func hasEscapeHint(reading *maintanalysis.SourceReading) bool {
	if reading.Mentions(maintanalysis.MarkWideWord) {
		return true
	}
	text := reading.Source.Text()
	// Comment-only type literals are still empty. A brace inside apparent
	// trivia could be real syntax after a string, so leave it to the AST.
	for _, rest, found := strings.Cut(text, "{"); found; _, rest, found = strings.Cut(rest, "{") {
		rest = jskit.TrimStart(rest)
		if strings.HasPrefix(rest, "/") {
			end := scanner.SkipTrivia(rest, 0)
			if strings.Contains(rest[:end], "{") {
				return true
			}
			rest = rest[end:]
		}
		if strings.HasPrefix(rest, "}") {
			return true
		}
	}
	return false
}

func checkEscapeCandidates(fileSystem vfs.FS, reading *maintanalysis.SourceReading, file string) []*rule.Finding {
	sourceFile := reading.Source
	if !typescriptFile.Test(file) || storyFile.Test(file) {
		return []*rule.Finding{}
	}
	// A nested workspace such as a top-level `test/` package still holds tests, whatever its own layout says.
	kind := sharedmisc.TestPathKindOf(file)
	if kind == sharedmisc.TestPathNone {
		kind = sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file })
	}
	if kind != sharedmisc.TestPathNone {
		return []*rule.Finding{}
	}
	if isGeneratedSource(sourceFile) {
		return []*rule.Finding{}
	}
	candidates := collectEscapes(reading)
	if len(candidates) == 0 {
		return []*rule.Finding{}
	}
	exportedNames := exportedLocalNames(sourceFile)
	anyDisabled := sync.OnceValue(func() func(int) bool { return lintDisabledLines(sourceFile, escapeRuleExplicitAny) })
	wideDisabled := sync.OnceValue(func() func(int) bool { return lintDisabledLines(sourceFile, escapeRuleUnsafeWideType) })
	support := sync.OnceValue(func() *testSupport { return testSupportOf(fileSystem, sourceFile, file) })
	usesMetadata := sync.OnceValue(func() bool { return metadataAPI.Test(sourceFile.Text()) })
	findings := make([]*rule.Finding, 0, len(candidates))
	for _, candidate := range candidates {
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, candidate.owner))
		disabled := wideDisabled
		if candidate.ruleID == escapeRuleExplicitAny {
			disabled = anyDisabled
		}
		contextualReason := contextOf(candidate, sourceFile, disabled(), exportedNames, usesMetadata)
		if contextualReason == "" {
			contextualReason = support().reasonFor(candidate.owner)
		}
		finding := rule.NewFinding(file, line+1, character+1, string(candidate.ruleID), escapeMessage(candidate))
		finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
		findings = append(findings, finding)
	}
	return findings
}
