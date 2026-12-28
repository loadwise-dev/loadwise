package taintpath

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// archiveField is `archiveFields.get(module)`: the field of an archive entry that names its path.
func archiveField(module string) (field string, ok bool) {
	switch module {
	case "adm-zip":
		return "entryName", true
	case "yauzl", "yauzl-promise":
		return "fileName", true
	case "unzipper":
		return "path", true
	case "tar-stream", "jszip", "node-stream-zip":
		return "name", true
	}
	return "", false
}

// scalar is `{ taint: 'scalar' } as const`.
func scalar() *model.TaintField {
	return &model.TaintField{Taint: model.TaintKindScalar}
}

func isEntryCollection(name string) bool {
	return name == "getEntries" || name == "entries"
}

func isEntryEvent(name string) bool {
	return name == "on" || name == "once"
}

const maxAliasDepth = 6

func unwrapped(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsAwaitExpression(node) {
		return unwrapped(tsx.Unreparse(node.Expression()))
	}
	return node
}

func constValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(node) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return tsx.Unreparse(declaration.Initializer())
	}
	return nil
}

// callbackInfo is the `Callback` interface: the call a function is passed to and the function's parameter position.
type callbackInfo struct {
	call  *ast.Node
	index int
}

func callbackOf(parameter *ast.Node) *callbackInfo {
	fn := parameter.Parent
	call := tsx.Parent(fn)
	if ast.IsCallExpression(call) && slices.Contains(callArguments(call), fn) {
		return &callbackInfo{call: call, index: slices.Index(tsx.Parameters(fn), parameter)}
	}
	return nil
}

// archiveModule recovers the module from an imported instance, an annotated receiver, or a local const chain. The
// result "" is the TS `undefined`.
func archiveModule(expression *ast.Node, typeChecker *checker.Checker, depth int) string {
	node := unwrapped(expression)
	if node == nil || depth >= maxAliasDepth {
		return ""
	}
	follow := func(child *ast.Node) string { return archiveModule(child, typeChecker, depth+1) }
	if ast.IsIdentifier(node) {
		named := securitybindings.ImportedFrom(node, typeChecker)
		if named == nil {
			named = securitybindings.DeclaredTypeImport(node, typeChecker)
		}
		if named != nil {
			return named.Module
		}
		if module := openedZipModule(node, typeChecker); module != "" {
			return module
		}
		return follow(constValue(node, typeChecker))
	}
	if ast.IsNewExpression(node) {
		return follow(tsx.Unreparse(node.Expression()))
	}
	if ast.IsPropertyAccessExpression(node) {
		return follow(tsx.Unreparse(node.Expression()))
	}
	if !ast.IsCallExpression(node) {
		return ""
	}
	library := securitybindings.LibraryCall(node, &rule.Context{Checker: typeChecker})
	if library != nil && library.Module != nil && *library.Module != "" {
		if _, known := archiveField(*library.Module); known {
			return *library.Module
		}
	}
	callee := unwrapped(tsx.Unreparse(node.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return ""
	}
	if callee.Name().Text() == "pipe" {
		arguments := callArguments(node)
		if len(arguments) == 0 {
			return follow(nil)
		}
		return follow(arguments[0])
	}
	return follow(tsx.Unreparse(callee.Expression()))
}

// openedZipModule is "yauzl" for the archive parameter of a yauzl `open` callback, otherwise "".
func openedZipModule(identifier *ast.Node, typeChecker *checker.Checker) string {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return ""
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsParameterDeclaration(declaration) {
		return ""
	}
	callback := callbackOf(declaration)
	if callback == nil {
		return ""
	}
	library := securitybindings.LibraryCall(callback.call, &rule.Context{Checker: typeChecker})
	if callback.index != 1 || library == nil || library.Module == nil || *library.Module != "yauzl" {
		return ""
	}
	called := library.Exported
	if library.Method != nil {
		called = library.Method
	}
	if called == nil || *called != "open" {
		return ""
	}
	return *library.Module
}

func collectionModule(expression *ast.Node, typeChecker *checker.Checker, depth int) string {
	node := unwrapped(expression)
	if node == nil || depth >= maxAliasDepth {
		return ""
	}
	if ast.IsIdentifier(node) {
		return collectionModule(constValue(node, typeChecker), typeChecker, depth+1)
	}
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "files" {
		return archiveModule(tsx.Unreparse(node.Expression()), typeChecker, 0)
	}
	if !ast.IsCallExpression(node) {
		return ""
	}
	access := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return ""
	}
	receiver, name := tsx.Unreparse(access.Expression()), access.Name()
	if isEntryCollection(name.Text()) {
		return archiveModule(receiver, typeChecker, 0)
	}
	if name.Text() == "values" && ast.IsIdentifier(receiver) && receiver.Text() == "Object" {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(receiver); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			arguments := callArguments(node)
			if len(arguments) == 0 {
				return collectionModule(nil, typeChecker, depth+1)
			}
			return collectionModule(arguments[0], typeChecker, depth+1)
		}
	}
	return ""
}

func entry(moduleName string, declaration *ast.Node) *model.ParameterSource {
	field, known := archiveField(moduleName)
	if !known || field == "" {
		return nil
	}
	fields := jskit.NewMap[string, *model.TaintField]()
	fields.Set(field, scalar())
	return &model.ParameterSource{Container: &model.TaintContainer{Fields: fields}, Label: nodeText(declaration.Name())}
}

// ArchiveParameter is archiveParameter: the archive-entry source a callback parameter receives, or nil.
func ArchiveParameter(parameter *ast.Node, typeChecker *checker.Checker) *model.ParameterSource {
	callback := callbackOf(parameter)
	if callback == nil {
		return nil
	}
	callee := unwrapped(tsx.Unreparse(callback.call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	receiver := tsx.Unreparse(callee.Expression())
	arguments := callArguments(callback.call)
	var event *ast.Node
	if len(arguments) > 0 {
		event = arguments[0]
	}
	if callback.index == 0 && isEntryEvent(method) && event != nil && ast.IsStringLiteralLike(event) && event.Text() == "entry" {
		return entry(archiveModule(receiver, typeChecker, 0), parameter)
	}
	if method != "forEach" {
		return nil
	}
	if archiveModule(receiver, typeChecker, 0) == "jszip" {
		if callback.index == 0 {
			return &model.ParameterSource{Taint: model.TaintKindScalar, Label: nodeText(parameter.Name())}
		}
		if callback.index == 1 {
			return entry("jszip", parameter)
		}
	}
	if callback.index == 0 {
		return entry(collectionModule(receiver, typeChecker, 0), parameter)
	}
	return nil
}

// ArchiveLoopEntry is archiveLoopEntry: the archive-entry source of a for-of variable, or nil.
func ArchiveLoopEntry(declaration *ast.Node, typeChecker *checker.Checker) *model.ParameterSource {
	loop := declaration.Parent.Parent
	if ast.IsForOfStatement(loop) {
		return entry(collectionModule(tsx.Unreparse(loop.Expression()), typeChecker, 0), declaration)
	}
	return nil
}
