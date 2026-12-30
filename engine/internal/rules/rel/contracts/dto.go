// Breaking changes in the classes a NestJS controller accepts with @Body() or returns. Syntax only: property names,
// optionality and written type text.
package contracts

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var responseDecorators = map[string]bool{
	"ApiResponse": true, "ApiOkResponse": true, "ApiCreatedResponse": true, "ApiAcceptedResponse": true,
	"ApiDefaultResponse": true,
}

var optionalDecorators = map[string]bool{"IsOptional": true, "ApiPropertyOptional": true}

var wrapperTypes = map[string]bool{"Promise": true, "Observable": true, "Array": true, "ReadonlyArray": true}

var whitespaceRun = jsre.MustCompile(`\s+`, "g")

const maxInheritanceDepth = 5

const (
	roleInput  = "input"
	roleOutput = "output"
)

func collapseSpace(text string) string {
	return whitespaceRun.Replace(text, func(*jsre.Match) string { return " " })
}

type decoratorInfo struct {
	name      string
	arguments []*ast.Node
}

func decoratorsOf(file *ast.SourceFile, node *ast.Node) []decoratorInfo {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return nil
	}
	var decorators []decoratorInfo
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind != ast.KindDecorator {
			continue
		}
		expression := modifier.Expression()
		var arguments []*ast.Node
		if expression.Kind == ast.KindCallExpression {
			arguments = tsx.Arguments(expression)
			expression = expression.Expression()
		}
		decorators = append(decorators, decoratorInfo{name: textOf(file, expression), arguments: arguments})
	}
	return decorators
}

// referencedClassNames are the classes a type node names, looking through wrappers, arrays and unions.
func referencedClassNames(typeNode *ast.Node, depth int) []string {
	if typeNode == nil {
		return nil
	}
	checkNesting(depth)
	var names []string
	through := func(nodes []*ast.Node) []string {
		for _, node := range nodes {
			names = append(names, referencedClassNames(node, depth+1)...)
		}
		return names
	}
	switch typeNode.Kind {
	case ast.KindArrayType:
		return referencedClassNames(typeNode.AsArrayTypeNode().ElementType, depth+1)
	case ast.KindUnionType:
		return through(typeNode.AsUnionTypeNode().Types.Nodes)
	case ast.KindParenthesizedType:
		return referencedClassNames(typeNode.AsParenthesizedTypeNode().Type, depth+1)
	case ast.KindTypeReference:
		reference := typeNode.AsTypeReferenceNode()
		if reference.TypeName.Kind != ast.KindIdentifier {
			return nil
		}
		name := reference.TypeName.Text()
		if !wrapperTypes[name] {
			return []string{name}
		}
		if reference.TypeArguments != nil {
			return through(reference.TypeArguments.Nodes)
		}
	}
	return nil
}

func apiResponseTypeNames(file *ast.SourceFile, decorator decoratorInfo) []string {
	if len(decorator.arguments) == 0 || decorator.arguments[0].Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	for _, member := range decorator.arguments[0].AsObjectLiteralExpression().Properties.Nodes {
		name := member.Name()
		if name == nil || textOf(file, name) != "type" {
			continue
		}
		if member.Kind != ast.KindPropertyAssignment {
			return nil
		}
		value := member.AsPropertyAssignment().Initializer
		if value != nil && value.Kind == ast.KindArrayLiteralExpression {
			elements := value.AsArrayLiteralExpression().Elements.Nodes
			if len(elements) == 0 {
				return nil
			}
			value = elements[0]
		}
		if value != nil && value.Kind == ast.KindIdentifier {
			return []string{value.Text()}
		}
		return nil
	}
	return nil
}

// importedSpecifiers maps each named import to its module.
func importedSpecifiers(file *ast.SourceFile) map[string]string {
	specifiers := map[string]string{}
	for _, statement := range file.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ModuleSpecifier == nil || declaration.ModuleSpecifier.Kind != ast.KindStringLiteral {
			continue
		}
		for _, element := range namedImports(declaration) {
			specifiers[element.Name().Text()] = declaration.ModuleSpecifier.Text()
		}
	}
	return specifiers
}

func namedImports(declaration *ast.ImportDeclaration) []*ast.Node {
	if declaration.ImportClause == nil {
		return nil
	}
	bindings := declaration.ImportClause.AsImportClause().NamedBindings
	if bindings == nil || bindings.Kind != ast.KindNamedImports {
		return nil
	}
	return bindings.AsNamedImports().Elements.Nodes
}

// controllerUsage is ControllerTypeUsage; imported is false where the specifier is null.
type controllerUsage struct {
	name      string
	role      string
	specifier string
	imported  bool
}

func controllerTypeUsages(text string) []controllerUsage {
	file := parseTypeScript("dto.ts", text)
	specifiers := importedSpecifiers(file)
	var usages []controllerUsage
	add := func(names []string, role string) {
		for _, name := range names {
			specifier, imported := specifiers[name]
			usages = append(usages, controllerUsage{name: name, role: role, specifier: specifier, imported: imported})
		}
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind != ast.KindMethodDeclaration {
			return
		}
		add(referencedClassNames(node.Type(), 0), roleOutput)
		for _, decorator := range decoratorsOf(file, node) {
			if responseDecorators[decorator.name] {
				add(apiResponseTypeNames(file, decorator), roleOutput)
			}
		}
		for _, parameter := range tsx.Parameters(node) {
			isBody := func(decorator decoratorInfo) bool { return decorator.name == "Body" }
			if slices.ContainsFunc(decoratorsOf(file, parameter), isBody) {
				add(referencedClassNames(parameter.Type(), 0), roleInput)
			}
		}
	})
	return usages
}

func findDeclaration(file *ast.SourceFile, className string) *ast.Node {
	for _, statement := range file.Statements.Nodes {
		if statement.Kind != ast.KindClassDeclaration && statement.Kind != ast.KindInterfaceDeclaration {
			continue
		}
		if name := statement.Name(); name != nil && name.Text() == className {
			return statement
		}
	}
	return nil
}

func eachUnionMember(typeNode *ast.Node, visit func(*ast.Node)) {
	typeNode = ast.SkipTypeParentheses(typeNode)
	if typeNode.Kind != ast.KindUnionType {
		visit(typeNode)
		return
	}
	for _, member := range typeNode.AsUnionTypeNode().Types.Nodes {
		eachUnionMember(member, visit)
	}
}

func dtoLiteralKey(literal *ast.Node, written string) string {
	if ast.IsStringLiteralLike(literal) {
		return jskit.JSONStringify(literal.Text())
	}
	negative := literal.Kind == ast.KindPrefixUnaryExpression && literal.AsPrefixUnaryExpression().Operator == ast.KindMinusToken
	if negative {
		literal = literal.AsPrefixUnaryExpression().Operand
	}
	if literal.Kind == ast.KindNumericLiteral {
		// Parse the magnitude separately because Number("-0x10") is NaN.
		if value, ok := jskit.ToNumber(strings.ReplaceAll(literal.Text(), "_", "")); ok {
			if negative {
				value = -value
			}
			return jskit.NumberToString(value)
		}
	}
	return written
}

// Compare literal values while keeping the original spelling for diagnostics.
// Only a union consisting entirely of literal types has a list of enum values.
func (property *dtoProperty) readType(file *ast.SourceFile, typeNode *ast.Node) {
	if typeNode == nil {
		return
	}
	var display []string
	property.members = jskit.NewSet[string]()
	eachUnionMember(typeNode, func(member *ast.Node) {
		if member.Kind != ast.KindLiteralType {
			written := collapseSpace(textOf(file, member))
			display = append(display, written)
			property.members.Add(written)
			property.literals = nil
			return
		}
		if len(display) == 0 {
			property.literals = jskit.NewMap[string, string]()
		}
		literal := member.AsLiteralTypeNode().Literal
		written := textOf(file, literal)
		display = append(display, written)
		key := dtoLiteralKey(literal, written)
		property.members.Add(key)
		if written == "" {
			property.literals = nil
		} else if property.literals != nil {
			property.literals.Set(key, written)
		}
	})
	property.typeText = strings.Join(display, " | ")
}

func isSubset(smaller *jskit.Set[string], larger *jskit.Set[string]) bool {
	for _, member := range smaller.Values() {
		if !larger.Has(member) {
			return false
		}
	}
	return true
}

type dtoProperty struct {
	name       string
	optional   bool
	hasDefault bool
	// typeText is empty without a type annotation.
	typeText string
	literals *jskit.Map[string, string]
	members  *jskit.Set[string]
	at       position
}

type dtoProperties = jskit.Map[string, dtoProperty]

func propertiesOf(file *ast.SourceFile, declaration *ast.Node) *dtoProperties {
	properties := jskit.NewMap[string, dtoProperty]()
	for _, member := range declaration.Members() {
		var questionToken, initializer *ast.Node
		switch member.Kind {
		case ast.KindPropertyDeclaration:
			if ast.HasStaticModifier(member) {
				continue
			}
			questionToken = member.AsPropertyDeclaration().PostfixToken
			initializer = member.AsPropertyDeclaration().Initializer
		case ast.KindPropertySignature:
			questionToken = member.AsPropertySignatureDeclaration().PostfixToken
		default:
			continue
		}
		nameNode := member.Name()
		if nameNode == nil || (nameNode.Kind != ast.KindIdentifier && nameNode.Kind != ast.KindStringLiteral) {
			continue
		}
		// TypeScript cannot decorate a property of an interface.
		decorated := member.Kind == ast.KindPropertyDeclaration &&
			slices.ContainsFunc(decoratorsOf(file, member), func(decorator decoratorInfo) bool { return optionalDecorators[decorator.name] })
		property := dtoProperty{
			name:       nameNode.Text(),
			optional:   decorated || (questionToken != nil && questionToken.Kind == ast.KindQuestionToken),
			hasDefault: initializer != nil,
			at:         positionOf(file, nameNode),
		}
		property.readType(file, member.Type())
		properties.Set(property.name, property)
	}
	return properties
}

func baseClassName(declaration *ast.Node) string {
	var clauses *ast.NodeList
	switch declaration.Kind {
	case ast.KindClassDeclaration:
		clauses = declaration.AsClassDeclaration().HeritageClauses
	case ast.KindInterfaceDeclaration:
		clauses = declaration.AsInterfaceDeclaration().HeritageClauses
	}
	if clauses == nil {
		return ""
	}
	for _, clause := range clauses.Nodes {
		heritage := clause.AsHeritageClause()
		if heritage.Token != ast.KindExtendsKeyword {
			continue
		}
		if len(heritage.Types.Nodes) == 0 {
			return ""
		}
		expression := heritage.Types.Nodes[0].Expression()
		if expression.Kind != ast.KindIdentifier {
			return ""
		}
		return expression.Text()
	}
	return ""
}

type propertySource struct {
	side        string
	file        string
	source      *ast.SourceFile
	declaration *ast.Node
	readModule  moduleReader
}

// allProperties are the own properties plus those inherited through `extends`, reported at the extending class since
// their own line is in another file.
func allProperties(from propertySource, depth int) *dtoProperties {
	properties := propertiesOf(from.source, from.declaration)
	baseName := baseClassName(from.declaration)
	if baseName == "" || depth >= maxInheritanceDepth {
		return properties
	}
	module := moduleSource{file: from.file, text: from.source.Text()}
	if specifier := importedSpecifiers(from.source)[baseName]; specifier != "" {
		imported, ok := from.readModule(from.side, from.file, specifier)
		if !ok {
			return properties
		}
		module = imported
	}
	baseFile := from.source
	if module.file != from.file {
		baseFile = parseTypeScript("dto.ts", module.text)
	}
	baseDeclaration := findDeclaration(baseFile, baseName)
	if baseDeclaration == nil || baseDeclaration == from.declaration {
		return properties
	}
	named := from.declaration
	if name := from.declaration.Name(); name != nil {
		named = name
	}
	at := positionOf(from.source, named)
	inherited := allProperties(propertySource{
		side: from.side, file: module.file, source: baseFile, declaration: baseDeclaration, readModule: from.readModule,
	}, depth+1)
	for _, name := range inherited.Keys() {
		if !properties.Has(name) {
			property, _ := inherited.Get(name)
			property.at = at
			properties.Set(name, property)
		}
	}
	return properties
}

type dtoComparison struct {
	findings            []*rule.Finding
	isInput, isOutput   bool
	forbidsUnknownInput bool
}

func (c *dtoComparison) report(ruleID string, side string, property dtoProperty, message string) {
	c.findings = append(c.findings, sideFinding(ruleID, side, property.at, message))
}

func (c *dtoComparison) removed(label string, property dtoProperty) {
	rejected := c.isInput && c.forbidsUnknownInput
	if !c.isOutput && !rejected {
		return
	}
	var texts []string
	if c.isOutput {
		texts = append(texts, "Response property "+label+" was removed. Clients that read it get undefined.")
	}
	if rejected {
		texts = append(texts, "Request property "+label+" was removed and the app rejects unknown properties (ValidationPipe forbidNonWhitelisted). Clients that still send it now get a 400 response.")
	}
	c.report("api-removed-field", "old", property, strings.Join(texts, " "))
}

// breaksClients: widening a request type and narrowing a response type keep old clients working.
func (c *dtoComparison) breaksClients(oldProperty, newProperty dtoProperty) bool {
	widened := isSubset(oldProperty.members, newProperty.members)
	narrowed := isSubset(newProperty.members, oldProperty.members)
	return (c.isInput && !widened) || (c.isOutput && !narrowed)
}

func (c *dtoComparison) present(label string, oldProperty, newProperty dtoProperty) {
	if c.isInput && (oldProperty.optional || oldProperty.hasDefault) && !newProperty.optional && !newProperty.hasDefault {
		c.report("api-required-input", "new", newProperty,
			"Request property "+label+" is now required. Clients that omit it get a 400 response.")
	}
	if oldProperty.literals != nil && newProperty.literals != nil {
		var removed []string
		oldProperty.literals.Each(func(key, written string) {
			if !newProperty.literals.Has(key) {
				removed = append(removed, written)
			}
		})
		if c.isInput && len(removed) > 0 {
			c.report("api-enum-value-removed", "new", newProperty,
				"Request property "+label+" no longer accepts "+strings.Join(removed, ", ")+". Clients that send it are rejected.")
		}
		if !c.isOutput || isSubset(newProperty.members, oldProperty.members) {
			return
		}
	}
	if oldProperty.typeText != "" && newProperty.typeText != "" && oldProperty.typeText != newProperty.typeText &&
		c.breaksClients(oldProperty, newProperty) {
		clients := "Clients that parse the old type break"
		if c.isInput {
			clients = "Clients that send the old type are rejected"
		}
		c.report("api-type-changed", "new", newProperty,
			"Property "+label+" changed type from "+oldProperty.typeText+" to "+newProperty.typeText+". "+clients+".")
	}
}

type dtoOptions struct {
	file                string
	forbidsUnknownInput bool
	readModule          moduleReader
}

// compareDto reports the breaking changes of one class used with the given roles.
func compareDto(oldText string, newText string, className string, roles map[string]bool, options dtoOptions) (findings []*rule.Finding, err error) {
	defer recoverContractError(&err)
	oldFile := parseTypeScript("dto.ts", oldText)
	newFile := parseTypeScript("dto.ts", newText)
	oldDeclaration := findDeclaration(oldFile, className)
	newDeclaration := findDeclaration(newFile, className)
	if oldDeclaration == nil || newDeclaration == nil {
		return nil, nil
	}
	oldProperties := allProperties(propertySource{side: "old", file: options.file, source: oldFile, declaration: oldDeclaration, readModule: options.readModule}, 0)
	newProperties := allProperties(propertySource{side: "new", file: options.file, source: newFile, declaration: newDeclaration, readModule: options.readModule}, 0)
	comparison := &dtoComparison{isInput: roles[roleInput], isOutput: roles[roleOutput], forbidsUnknownInput: options.forbidsUnknownInput}
	for _, name := range oldProperties.Keys() {
		oldProperty, _ := oldProperties.Get(name)
		label := className + "." + name
		if newProperty, ok := newProperties.Get(name); ok {
			comparison.present(label, oldProperty, newProperty)
		} else {
			comparison.removed(label, oldProperty)
		}
	}
	if comparison.isInput {
		for _, name := range newProperties.Keys() {
			property, _ := newProperties.Get(name)
			if oldProperties.Has(name) || property.optional || property.hasDefault {
				continue
			}
			comparison.report("api-required-input", "new", property,
				"Request property "+className+"."+name+" is new and required. Clients that do not send it get a 400 response.")
		}
	}
	return comparison.findings, nil
}
