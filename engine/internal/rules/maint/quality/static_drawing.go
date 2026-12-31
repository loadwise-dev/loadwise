package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const staticDrawingReason = "This module holds one component that only returns a single static SVG drawing. Its length is the drawing itself, so there is no second responsibility to split off."

var (
	// Elements that can hold a page or a program (`foreignObject`, `script`, `a`) or a stylesheet are left out, and
	// `symbol`: a sprite of symbols is a collection of pictures that can be split.
	drawingElements = jskit.NewSet("svg", "g", "path", "rect", "circle", "ellipse", "line", "polyline", "polygon",
		"text", "tspan", "textPath", "title", "desc", "metadata", "defs", "use", "marker", "pattern", "mask", "clipPath",
		"image", "view", "switch", "linearGradient", "radialGradient", "stop", "filter", "animate", "animateMotion",
		"animateTransform", "mpath", "set", "feBlend", "feColorMatrix", "feComponentTransfer", "feComposite",
		"feConvolveMatrix", "feDiffuseLighting", "feDisplacementMap", "feDistantLight", "feDropShadow", "feFlood", "feFuncA",
		"feFuncB", "feFuncG", "feFuncR", "feGaussianBlur", "feImage", "feMerge", "feMergeNode", "feMorphology", "feOffset",
		"fePointLight", "feSpecularLighting", "feSpotLight", "feTile", "feTurbulence")
	// An event handler or raw markup makes the element more than a drawing.
	activeAttribute = regexp.MustCompile(`^(?:on[A-Z]|dangerouslySetInnerHTML$)`)
)

// drawingModule collects what the statements of a module declare while they still fit one static drawing.
type drawingModule struct {
	imported map[string]bool
	// The component, and the names given to it after a wrapper such as `memo`.
	componentNames map[string]bool
	exported       bool
	drawing        *ast.Node
}

// staticDrawingModule is for a file that is one picture: a single component that returns one <svg> without any logic.
// A second component, a helper or a constant beside it is something to move out, so the file stays reportable.
// So does a file that is only over the limit because of the types beside a smaller drawing.
func staticDrawingModule(source *ast.SourceFile, limit int) bool {
	module := drawingModule{imported: map[string]bool{}, componentNames: map[string]bool{}}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !module.accepts(statement) {
			return false
		}
	}
	return module.exported && module.drawing != nil && linesOfCode(source, module.drawing) > limit
}

func (module *drawingModule) accepts(statement *ast.Node) bool {
	switch {
	case isDirective(statement), ast.IsTypeAliasDeclaration(statement), ast.IsInterfaceDeclaration(statement):
		return true
	case ast.IsImportDeclaration(statement):
		module.addImports(statement.ImportClause())
		return true
	case ast.IsFunctionDeclaration(statement):
		name := ""
		if statement.Name() != nil {
			name = statement.Name().Text()
		}
		return module.acceptsComponent(name, statement, tsx.HasModifier(statement, ast.KindExportKeyword))
	case ast.IsVariableStatement(statement):
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) || declarations[0].Initializer() == nil {
			return false
		}
		return module.acceptsComponent(declarations[0].Name().Text(), declarations[0].Initializer(), tsx.HasModifier(statement, ast.KindExportKeyword))
	}
	exported := exportedValue(statement)
	return exported != nil && module.acceptsComponent("", exported, true)
}

func (module *drawingModule) addImports(clause *ast.Node) {
	if clause == nil {
		return
	}
	if clause.Name() != nil {
		module.imported[clause.Name().Text()] = true
	}
	bindings := clause.AsImportClause().NamedBindings
	switch {
	case bindings == nil:
	case ast.IsNamedImports(bindings):
		for _, item := range bindings.Elements() {
			module.imported[item.Name().Text()] = true
		}
	default:
		module.imported[bindings.Name().Text()] = true
	}
}

// acceptsComponent takes the first component of the module, and after it only that component under another name.
func (module *drawingModule) acceptsComponent(name string, value *ast.Node, exported bool) bool {
	value = module.withoutWrappers(value)
	known := ast.IsIdentifier(value) && module.componentNames[value.Text()]
	if !known {
		if module.drawing != nil {
			return false
		}
		module.drawing = onlyDrawing(value)
		if module.drawing == nil {
			return false
		}
	}
	module.componentNames[name] = true
	module.exported = module.exported || exported
	return true
}

// withoutWrappers finds the component in `memo(forwardRef(component))`. The wrapper has to come from another file,
// and a second argument could hold logic.
func (module *drawingModule) withoutWrappers(value *ast.Node) *ast.Node {
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	for ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 1 {
		callee := value.Expression()
		if ast.IsPropertyAccessExpression(callee) {
			callee = callee.Expression()
		}
		if !ast.IsIdentifier(callee) || !module.imported[callee.Text()] {
			return value
		}
		value = ast.SkipOuterExpressions(tsx.Arguments(value)[0], ast.OEKAll)
	}
	return value
}

// onlyDrawing is the <svg> of a component that does nothing but return it, or nil.
func onlyDrawing(component *ast.Node) *ast.Node {
	if !isInlineFunction(component) && !ast.IsFunctionDeclaration(component) || component.Body() == nil {
		return nil
	}
	props, plain := plainProps(component)
	if !plain {
		return nil
	}
	returned := component.Body()
	if ast.IsBlock(returned) {
		statements := tsx.Statements(returned)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return nil
		}
		returned = statements[0].Expression()
	}
	returned = ast.SkipOuterExpressions(returned, ast.OEKAll)
	if tagOf(returned) != "svg" || !isStaticDrawing(returned, props) {
		return nil
	}
	return returned
}

// plainProps lists the names a component gives to its props. A default that is computed is logic of its own.
func plainProps(component *ast.Node) (map[string]bool, bool) {
	props := map[string]bool{}
	for _, parameter := range tsx.Parameters(component) {
		if !hasPlainDefault(parameter) {
			return nil, false
		}
		if ast.IsIdentifier(parameter.Name()) {
			props[parameter.Name().Text()] = true
			continue
		}
		if !ast.IsObjectBindingPattern(parameter.Name()) {
			return nil, false
		}
		for _, element := range parameter.Name().Elements() {
			if element.Name() == nil || !ast.IsIdentifier(element.Name()) || !hasPlainDefault(element) {
				return nil, false
			}
			props[element.Name().Text()] = true
		}
	}
	return props, true
}

func hasPlainDefault(binding *ast.Node) bool {
	return binding.Initializer() == nil || onlyLiterals(binding.Initializer(), nil)
}

func tagOf(element *ast.Node) string {
	if ast.IsJsxElement(element) {
		element = element.AsJsxElement().OpeningElement
	}
	if !ast.IsJsxOpeningElement(element) && !ast.IsJsxSelfClosingElement(element) || !ast.IsIdentifier(element.TagName()) {
		return ""
	}
	return element.TagName().Text()
}

func isStaticDrawing(element *ast.Node, props map[string]bool) bool {
	if !drawingElements.Has(tagOf(element)) {
		return false
	}
	opening := element
	if ast.IsJsxElement(element) {
		opening = element.AsJsxElement().OpeningElement
		for _, child := range element.AsJsxElement().Children.Nodes {
			if !isStaticChild(child, props) {
				return false
			}
		}
	}
	for _, attribute := range opening.Attributes().Properties() {
		if !isStaticAttribute(attribute, props) {
			return false
		}
	}
	return true
}

func isStaticChild(child *ast.Node, props map[string]bool) bool {
	switch {
	case ast.IsJsxText(child):
		return true
	case ast.IsJsxExpression(child):
		return isStaticValue(child.Expression(), props)
	}
	return isStaticDrawing(child, props)
}

func isStaticAttribute(attribute *ast.Node, props map[string]bool) bool {
	if ast.IsJsxSpreadAttribute(attribute) {
		return isPlainProp(attribute.Expression(), props)
	}
	if ast.IsIdentifier(attribute.Name()) && activeAttribute.MatchString(attribute.Name().Text()) {
		return false
	}
	value := attribute.Initializer()
	if value != nil && ast.IsJsxExpression(value) {
		value = value.Expression()
	}
	return isStaticValue(value, props)
}

// isStaticValue accepts nothing at all too: `focusable` has no value and `{/* note */}` no expression.
func isStaticValue(value *ast.Node, props map[string]bool) bool {
	return value == nil || isPlainProp(value, props) || onlyLiterals(value, props)
}

func isPlainProp(value *ast.Node, props map[string]bool) bool {
	if ast.IsPropertyAccessExpression(value) {
		value = value.Expression()
	}
	return ast.IsIdentifier(value) && props[value.Text()]
}
