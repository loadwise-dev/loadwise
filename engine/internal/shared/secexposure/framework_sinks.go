// Port of lib/security/exposure/framework-sinks.ts.
// Framework-specific receivers for the frontend security rules: Angular `ElementRef`, `Renderer2`
// and `@HostListener`, Solid JSX, Lit's unsafe directives and React Native AsyncStorage. Each one is
// recognised by its import or declared type, never by a variable name.
package secexposure

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	angularCore        = "@angular/core"
	angularCorePath    = "/node_modules/@angular/core/"
	hostMessageEvent   = "window:message"
	eventArgument      = "$event"
	asyncStorageModule = "@react-native-async-storage/async-storage"
)

var (
	senderArguments        = jsre.MustCompile(`^\$event\??\.(?:origin|source)\b`, "")
	dataArgument           = jsre.MustCompile(`^\$event\??\.data\b`, "")
	jsxImportSourcePattern = jsre.MustCompile(`@jsxImportSource\s+(\S+)`, "")
	solidModule            = jsre.MustCompile(`^(?:solid-js(?:\/|$)|@solidjs\/)`, "")
	litUnsafeModule        = jsre.MustCompile(`^lit(?:-html)?\/directives\/unsafe-(?:html|svg|mathml)(?:\.js)?$`, "")
	// Renderers whose JSX is not Solid's; a manifest naming one of them is not read as a Solid app.
	otherJSXRuntimes    = []string{"react", "react-dom", "preact"}
	litUnsafeDirectives = map[string]bool{"unsafeHTML": true, "unsafeSVG": true, "unsafeMathML": true}
)

func declarationOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// importBinding is the `{ module, exported }` importOf returns.
type importBinding struct {
	module   string
	exported string
}

// `import { X as local } from 'module'` -> { module, exported: 'X' }; default imports export 'default'.
func importOf(declaration *ast.Node) (importBinding, bool) {
	if declaration == nil || (!ast.IsImportSpecifier(declaration) && !ast.IsImportClause(declaration)) {
		return importBinding{}, false
	}
	statement := ast.FindAncestor(declaration, ast.IsImportDeclaration)
	if statement == nil || !ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) {
		return importBinding{}, false
	}
	exported := "default"
	if ast.IsImportSpecifier(declaration) {
		importName := declaration.AsImportSpecifier().PropertyName
		if importName == nil {
			importName = declaration.Name()
		}
		exported = importName.Text()
	}
	return importBinding{module: statement.AsImportDeclaration().ModuleSpecifier.Text(), exported: exported}, true
}

func isImportedFrom(node *ast.Node, typeChecker *checker.Checker, module string, exported string) bool {
	binding, ok := importOf(declarationOf(node, typeChecker))
	return ok && binding.module == module && binding.exported == exported
}

// `el: ElementRef` or `private renderer: Renderer2` annotated with the @angular/core import; this
// holds even when Angular's types are not installed and the value is typed `any`.
func annotatedWithAngular(node *ast.Node, className string, typeChecker *checker.Checker) bool {
	name := node
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name()
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	declaration := declarationOf(name, typeChecker)
	if declaration == nil {
		return false
	}
	annotation := securitybindings.TypeAnnotationOf(declaration)
	if annotation == nil || !ast.IsTypeReferenceNode(annotation) || !ast.IsIdentifier(annotation.AsTypeReferenceNode().TypeName) {
		return false
	}
	return isImportedFrom(annotation.AsTypeReferenceNode().TypeName, typeChecker, angularCore, className)
}

func isAngularInstance(expression *ast.Node, className string, typeChecker *checker.Checker) bool {
	node := UnwrapAwaited(expression)
	symbol := typeChecker.GetTypeAtLocation(node).Symbol()
	typed := symbol != nil && symbol.Name == className &&
		slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
			return strings.Contains(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()), angularCorePath)
		})
	return typed || annotatedWithAngular(node, className, typeChecker)
}

// IsAngularNativeElement is isAngularNativeElement: `this.host.nativeElement`, or a `const` holding it: Angular types
// it `any`, so the DOM rules cannot see that it is an element. followed is false for the first call (the TS default).
func IsAngularNativeElement(expression *ast.Node, typeChecker *checker.Checker, followed bool) bool {
	node := UnwrapAwaited(expression)
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "nativeElement" {
		return isAngularInstance(node.Expression(), "ElementRef", typeChecker)
	}
	if followed || !ast.IsIdentifier(node) {
		return false
	}
	declaration := declarationOf(node, typeChecker)
	isConst := declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0
	return isConst && declaration.Initializer() != nil && IsAngularNativeElement(declaration.Initializer(), typeChecker, true)
}

// RendererHtmlPropertyResult is the `{ property, value }` object rendererHtmlProperty returns.
type RendererHtmlPropertyResult struct {
	Property string
	Value    *ast.Node
}

// RendererHtmlProperty is rendererHtmlProperty: `this.renderer.setProperty(el, 'innerHTML', html)` -> the property
// name and the value; nil is TS undefined.
func RendererHtmlProperty(call *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) *RendererHtmlPropertyResult {
	arguments := tsx.Arguments(call)
	if len(arguments) < 3 {
		return nil
	}
	property, value := arguments[1], tsx.Unreparse(arguments[2])
	name := UnwrapAwaited(property)
	if value == nil || name == nil || !ast.IsStringLiteralLike(name) {
		return nil
	}
	if !isAngularInstance(receiver, "Renderer2", typeChecker) {
		return nil
	}
	return &RendererHtmlPropertyResult{Property: name.Text(), Value: value}
}

// HostMessageListenerKind is the `kind` of the TS type HostMessageListener.
type HostMessageListenerKind string

const (
	HostMessageListenerKindEvent    HostMessageListenerKind = "event"
	HostMessageListenerKindDataOnly HostMessageListenerKind = "data-only"
)

// HostMessageListenerInfo is the TS type HostMessageListener (renamed: the function below has that name). EventIndex
// is set only for the 'event' kind.
type HostMessageListenerInfo struct {
	Kind       HostMessageListenerKind
	Handler    *ast.Node
	EventIndex int
}

func argumentTexts(argument *ast.Node) ([]string, bool) {
	if argument == nil {
		return nil, false
	}
	list := UnwrapAwaited(argument)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil, false
	}
	elements := list.Elements()
	if !slices.ContainsFunc(elements, func(element *ast.Node) bool { return !ast.IsStringLiteralLike(element) }) {
		texts := make([]string, len(elements))
		for index, element := range elements {
			texts[index] = jskit.Trim(element.Text())
		}
		return texts, true
	}
	return nil, false
}

// Whether the method body reads the parameter at `index`.
func readsParameter(handler *ast.Node, index int, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(handler)
	if index >= len(parameters) || !ast.IsIdentifier(parameters[index].Name()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(parameters[index].Name())
	if symbol == nil || handler.Body() == nil {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(handler.Body())
}

// HostMessageListener is hostMessageListener: `@HostListener('window:message', ['$event']) onMessage(event) {...}`:
// the method and the parameter that receives the event. Passing only `$event.data` leaves the method no way to check
// the sender. A separately mapped `$event.origin` or `$event.source` counts as a sender check; nil is TS undefined.
func HostMessageListener(call *ast.Node, typeChecker *checker.Checker) *HostMessageListenerInfo {
	callee := UnwrapAwaited(call.Expression())
	decorator := tsx.Parent(call)
	if !ast.IsDecorator(decorator) || !ast.IsMethodDeclaration(tsx.Parent(decorator)) || !ast.IsIdentifier(callee) {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	eventName := arguments[0]
	var argumentList *ast.Node
	if len(arguments) > 1 {
		argumentList = arguments[1]
	}
	if !ast.IsStringLiteralLike(eventName) || jskit.Trim(eventName.Text()) != hostMessageEvent {
		return nil
	}
	if !isImportedFrom(callee, typeChecker, angularCore, "HostListener") {
		return nil
	}
	texts, ok := argumentTexts(argumentList)
	if !ok {
		return nil
	}
	handler := tsx.Parent(decorator)
	if slices.ContainsFunc(texts, senderArguments.Test) {
		return nil
	}
	if eventIndex := slices.Index(texts, eventArgument); eventIndex != -1 {
		return &HostMessageListenerInfo{Kind: HostMessageListenerKindEvent, Handler: handler, EventIndex: eventIndex}
	}
	dataIndex := slices.IndexFunc(texts, dataArgument.Test)
	if dataIndex != -1 && readsParameter(handler, dataIndex, typeChecker) {
		return &HostMessageListenerInfo{Kind: HostMessageListenerKindDataOnly, Handler: handler}
	}
	return nil
}

// TypeScript reads `@jsxImportSource` only from the comments before the file's first token.
func jsxImportSourcePragma(text string) (string, bool) {
	for commentRange := range scanner.GetLeadingCommentRanges(nil, text, 0) {
		if match := jsxImportSourcePattern.Exec(text[commentRange.Pos():commentRange.End()]); match != nil {
			if runtime, matched := match.Group(1); matched {
				return runtime, true
			}
		}
	}
	return "", false
}

func manifestIsSolid(manifest Manifest, _ string) (answer bool, defined bool) {
	for _, name := range otherJSXRuntimes {
		if _, declared := DeclaredRange(manifest, name); declared {
			return false, true
		}
	}
	if _, declared := DeclaredRange(manifest, "solid-js"); declared {
		return true, true
	}
	return false, false
}

// IsSolidJsxFile is isSolidJsxFile: whether JSX in a file compiles with Solid, which writes `innerHTML` and URL props
// to the DOM as given. A `@jsxImportSource` pragma decides; then a solid-js import; then the nearest package.json that
// declares a JSX runtime, which must be solid-js alone. It reads package.json files.
func IsSolidJsxFile(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	if pragma, ok := jsxImportSourcePragma(sourceFile.Text()); ok {
		return solidModule.Test(pragma)
	}
	importsSolid := slices.ContainsFunc(sourceFile.Statements.Nodes, func(statement *ast.Node) bool {
		return ast.IsImportDeclaration(statement) &&
			ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) &&
			solidModule.Test(statement.AsImportDeclaration().ModuleSpecifier.Text())
	})
	return importsSolid || NearestManifestAnswer(fileSystem, sourceFile.FileName(), manifestIsSolid)
}

// LitUnsafeDirective is litUnsafeDirective: `unsafeHTML(x)`, `unsafeSVG(x)` imported from `lit/directives/*` or
// `lit-html/directives/*`; ok is false when the TS returns undefined.
func LitUnsafeDirective(call *ast.Node, typeChecker *checker.Checker) (directive string, ok bool) {
	callee := UnwrapAwaited(call.Expression())
	if !ast.IsIdentifier(callee) {
		return "", false
	}
	binding, found := importOf(declarationOf(callee, typeChecker))
	if !found || !litUnsafeModule.Test(binding.module) || !litUnsafeDirectives[binding.exported] {
		return "", false
	}
	return binding.exported, true
}

// IsAsyncStorage is isAsyncStorage: `AsyncStorage.setItem(...)` with the default import of the community AsyncStorage
// package.
func IsAsyncStorage(receiver *ast.Node, typeChecker *checker.Checker) bool {
	node := UnwrapAwaited(receiver)
	return ast.IsIdentifier(node) && isImportedFrom(node, typeChecker, asyncStorageModule, "default")
}
