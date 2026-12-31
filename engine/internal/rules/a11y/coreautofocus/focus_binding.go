package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The wrappers a reference is read through: React's `.current`, Vue's `.value`, Angular's `.nativeElement` and the
// view of a CodeMirror component.
var referenceWrappers = map[string]bool{"current": true, "value": true, "nativeElement": true, "view": true}

// referencePath is a plain name such as `inputRef`, `this.input` or `editor.inputRef`, without the wrappers at its end.
// It is "" for any other expression.
func referencePath(expression *ast.Node) string {
	expression = bareExpression(expression)
	switch {
	case expression == nil:
		return ""
	case expression.Kind == ast.KindThisKeyword:
		return "this"
	case ast.IsIdentifier(expression):
		return expression.Text()
	case ast.IsPropertyAccessExpression(expression):
		owner, name := referencePath(expression.Expression()), expression.Name().Text()
		// `this.view` is a field of the class, not a wrapper around it.
		if owner == "" || owner != "this" && referenceWrappers[name] {
			return owner
		}
		return owner + "." + name
	}
	return ""
}

var queryName = regexp.MustCompile(`^(?:ViewChild|viewChild|required|useTemplateRef)$`)

// queriedReference is the name in the template that a declaration looks up: `@ViewChild('area') area`,
// `area = viewChild('area')` or `const area = useTemplateRef('area')`.
func queriedReference(declarations []*ast.Node) string {
	if len(declarations) != 1 {
		return ""
	}
	queries := []*ast.Node{valueOf(declarations)}
	for _, decorator := range declarations[0].Decorators() {
		queries = append(queries, bareExpression(decorator.Expression()))
	}
	for _, query := range queries {
		if query == nil || !ast.IsCallExpression(query) || !queryName.MatchString(calledName(query)) || len(tsx.Arguments(query)) == 0 {
			continue
		}
		if name := bareExpression(tsx.Arguments(query)[0]); ast.IsStringLiteralLike(name) {
			return name.Text()
		}
	}
	return ""
}

// focusBinding is one element and a name the markup gives it.
type focusBinding struct {
	focusTarget
	element   *template.MarkupElement
	ancestors []*template.MarkupElement
}

type focusBindingsKey struct{}

// focusBindings are the elements of the document with a ref, an id or an editor, found once.
func focusBindings(context *RuleContext) []focusBinding {
	return context.Document.Memo(focusBindingsKey{}, func() any {
		finder := &bindingFinder{context: context, code: codeOf(context)}
		finder.visit(context.Document.Roots, nil)
		return finder.found
	}).([]focusBinding)
}

type bindingFinder struct {
	context *RuleContext
	code    *componentCode
	found   []focusBinding
}

func (finder *bindingFinder) visit(elements, ancestors []*template.MarkupElement) {
	for _, element := range elements {
		for _, attribute := range element.Attributes {
			for _, target := range finder.targetsOf(element, attribute) {
				finder.found = append(finder.found, focusBinding{target, element, ancestors})
			}
		}
		// A .ts file holds no JSX, so its markup is an Angular inline template.
		if file := finder.context.Document.File; !isScriptFile(file) || strings.HasSuffix(file, ".ts") {
			for _, name := range writtenReference.FindAllStringSubmatch(ownTag(element, finder.context.Document), -1) {
				finder.found = append(finder.found, focusBinding{focusTarget{focusedRef, name[1] + name[2]}, element, ancestors})
			}
		}
		finder.visit(element.Children, append(ancestors[:len(ancestors):len(ancestors)], element))
	}
}

// Svelte's `bind:this={input}` and Angular's `#input`, which the parser does not keep as attributes.
var writtenReference = regexp.MustCompile(`\sbind:this\s*=\s*["']?\{\s*([\w$.]+)\s*\}|\s#([\w$]+)[\s=/>]`)

func (finder *bindingFinder) targetsOf(element *template.MarkupElement, attribute *template.MarkupAttribute) []focusTarget {
	kind := focusedRef
	switch attribute.Name {
	case "ref", "inputref":
	case "id":
		kind = focusedID
	case "editor":
		// A toolbar takes the editor too, but only the editor component draws it.
		if !isEditorComponent(element, finder.code) {
			return nil
		}
		kind = focusedEditor
	case "editordidmount", "onmount", "oncreateeditor":
		return refTargets(finder.assignedOnMount(attribute))
	default:
		return nil
	}
	if attribute.Value.Kind == template.MarkupValueStatic {
		if kind == focusedID {
			kind = focusedLiteralID
		}
		return []focusTarget{{kind, attribute.Value.Text}}
	}
	value := finder.valueOfAttribute(attribute)
	if value == nil {
		return nil
	}
	if kind == focusedRef {
		return refTargets(finder.boundReferences(value))
	}
	return []focusTarget{{kind, referencePath(value)}}
}

func refTargets(names []string) []focusTarget {
	var targets []focusTarget
	for _, name := range names {
		if name != "" {
			targets = append(targets, focusTarget{focusedRef, name})
		}
	}
	return targets
}

func (finder *bindingFinder) valueOfAttribute(attribute *template.MarkupAttribute) *ast.Node {
	file := parseCode("("+template.WrittenValue(finder.context.Document, attribute)+")", core.ScriptKindTSX)
	if file == nil || len(tsx.Statements(file.AsNode())) != 1 || !ast.IsExpressionStatement(tsx.Statements(file.AsNode())[0]) {
		return nil
	}
	return bareExpression(tsx.Statements(file.AsNode())[0].Expression())
}

var mergingCall = regexp.MustCompile(`(?i)^(?:use)?(?:merge|compose|combine|fork)\w*refs?$`)

// boundReferences are the names a `ref` fills: the ref itself, those a merged ref passes the element on to, or the
// variable that a callback assigns the element to.
func (finder *bindingFinder) boundReferences(value *ast.Node) []string {
	if ast.IsIdentifier(value) {
		if merged := valueOf(finder.code.variables[value.Text()]); merged != nil && isMergingCall(merged) {
			return append(mergedReferences(merged), value.Text())
		}
	}
	if isMergingCall(value) {
		return mergedReferences(value)
	}
	if ast.IsFunctionExpressionOrArrowFunction(value) {
		return assignedParameter(value)
	}
	return []string{referencePath(value)}
}

func isMergingCall(value *ast.Node) bool {
	return ast.IsCallExpression(value) && mergingCall.MatchString(calledName(value))
}

func mergedReferences(call *ast.Node) []string {
	var names []string
	for _, argument := range tsx.Arguments(call) {
		argument = bareExpression(argument)
		if !ast.IsArrayLiteralExpression(argument) {
			names = append(names, referencePath(argument))
			continue
		}
		for _, element := range argument.Elements() {
			names = append(names, referencePath(element))
		}
	}
	return names
}

// assignedParameter are the names a function assigns its first parameter to: `node => { this.input = node; }`.
func assignedParameter(function *ast.Node) []string {
	parameters := tsx.Parameters(function)
	if len(parameters) == 0 || declaredIdentifier(parameters[0]) == "" || function.Body() == nil {
		return nil
	}
	parameter := declaredIdentifier(parameters[0])
	var names []string
	tsx.ForEachDescendant(function.Body(), func(node *ast.Node) {
		if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return
		}
		if assigned := bareExpression(node.AsBinaryExpression().Right); ast.IsIdentifier(assigned) && assigned.Text() == parameter {
			names = append(names, referencePath(node.AsBinaryExpression().Left))
		}
	})
	return names
}

// assignedOnMount are the names under which a component keeps the editor that its mount callback receives.
func (finder *bindingFinder) assignedOnMount(attribute *template.MarkupAttribute) []string {
	value := finder.valueOfAttribute(attribute)
	if value == nil {
		return nil
	}
	function := memoizedFunction(value)
	if member, isMember := strings.CutPrefix(referencePath(value), "this."); isMember {
		function = functionOf(finder.code.members[member])
	} else if ast.IsIdentifier(value) {
		function = functionOf(finder.code.variables[value.Text()])
	}
	if function == nil {
		return nil
	}
	return assignedParameter(function)
}

// isBoundToTabStop reports that the file gives the name to an element, and that Tab reaches every element it gives it to.
func isBoundToTabStop(target focusTarget, context *RuleContext) bool {
	code := codeOf(context)
	bound := false
	for _, binding := range focusBindings(context) {
		if binding.focusTarget != target {
			continue
		}
		if !isProvenTabStop(binding, code, context.Document) {
			return false
		}
		bound = true
	}
	return bound
}

func isProvenTabStop(binding focusBinding, code *componentCode, document *template.MarkupDocument) bool {
	element := binding.element
	// What is spread can hold a negative tabindex.
	if element.HasSpreadAttributes {
		return false
	}
	if element.IsIntrinsic {
		return isNativeTabStop(element, binding.ancestors)
	}
	focus := template.AttributeNamed(element, "tabindex")
	if focus != nil && (focus.Value.Kind != template.MarkupValueStatic || !hasNonnegativeTabindex(focus.Value.Text)) {
		return false
	}
	if _, disabled := template.StaticAttributeText(element, "disabled"); disabled {
		return false
	}
	if isEditorComponent(element, code) {
		return !takenOutOfTabOrder.MatchString(document.Text)
	}
	return binding.kind != focusedEditor && isFieldComponent(element, code, document)
}

// isNativeTabStop leaves out a computed `disabled` or `type`: whatever it is, a field that cannot have focus gets none
// from the click either.
func isNativeTabStop(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	known := *element
	known.Attributes = slices.DeleteFunc(slices.Clone(element.Attributes), func(attribute *template.MarkupAttribute) bool {
		return (attribute.Name == "disabled" || attribute.Name == "type") && attribute.Value.Kind == template.MarkupValueDynamic
	})
	return IsKnownTabStop(&known, ancestors)
}

// A field component that only wraps a file picker often keeps the input itself out of the Tab order.
var hiddenField = regexp.MustCompile(`(?i)file|upload|hidden`)

// removedTabStop is a tabindex attribute that is not plainly zero or more.
var removedTabStop = regexp.MustCompile(`(?i)\btabindex\s*=\s*["'{\s]*[^"'{\s\d]`)

// isFieldComponent goes by the name. The file can contradict the name of a component that it declares itself.
func isFieldComponent(element *template.MarkupElement, code *componentCode, document *template.MarkupDocument) bool {
	if !textFieldName.MatchString(element.TagName) || hiddenField.MatchString(element.TagName) {
		return false
	}
	return len(code.variables[element.TagName]) == 0 || !removedTabStop.MatchString(document.Text)
}

// Editors whose editable area is in the Tab order unless an option says otherwise.
var editorComponents = map[importedComponent]bool{
	{"@tiptap/react", "EditorContent"}:          true,
	{"@tiptap/vue-2", "EditorContent"}:          true,
	{"@tiptap/vue-3", "EditorContent"}:          true,
	{"draft-js", "Editor"}:                      true,
	{"@draft-js-plugins/editor", defaultExport}: true,
	{"react-quill", defaultExport}:              true,
	{"react-quill-new", defaultExport}:          true,
	{"@uiw/react-codemirror", defaultExport}:    true,
	{"@monaco-editor/react", defaultExport}:     true,
	{"@monaco-editor/react", "Editor"}:          true,
	{"react-monaco-editor", defaultExport}:      true,
}

// An editor option or attribute that keeps Tab from reaching the editor, or that may do so because it is computed.
var takenOutOfTabOrder = regexp.MustCompile(`(?i)\btabindex['"]?\s*:\s*['"]?[^'"\s\d]`)

func isEditorComponent(element *template.MarkupElement, code *componentCode) bool {
	return editorComponents[code.imports[componentName(element.TagName)]]
}

var tagWord = regexp.MustCompile(`(?:^|-)([a-z])`)

// componentName is the imported name a Vue template can also write as `editor-content`.
func componentName(tag string) string {
	if !strings.Contains(tag, "-") {
		return tag
	}
	return tagWord.ReplaceAllStringFunc(tag, func(start string) string { return strings.ToUpper(strings.TrimPrefix(start, "-")) })
}
