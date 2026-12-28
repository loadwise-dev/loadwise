// The options a logger was created with, read from its visible creations: the creating call, the
// parents of child loggers, `const` aliases, imports, destructurings and object-literal properties,
// and every write to a class logger property.
package loggerconfig

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Aliases, parents, imports and destructurings followed before the creation is treated as unknown.
const maxCreationDepth = 6

// OptionValue is the TS `Expression | 'unknown' | undefined`: the zero value is `undefined` (a known
// absent option), Unknown is `'unknown'` (opaque options), otherwise Expression holds the value.
// Each possible creation keeps its own setting, including a known absent option.
type OptionValue struct {
	Expression *ast.Node
	Unknown    bool
}

func (value OptionValue) isUndefined() bool {
	return value.Expression == nil && !value.Unknown
}

var unknownOption = OptionValue{Unknown: true}

func isUndefinedValue(value *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsIdentifier(value) && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

func readsLoggerValue(reference *ast.Node, typeChecker *checker.Checker) bool {
	node := reference
	// A direct logger option or binding is read by the logger.
	for {
		parent := tsx.Parent(node)
		if !(ast.IsPropertyAssignment(parent) ||
			ast.IsShorthandPropertyAssignment(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsArrayLiteralExpression(parent)) {
			break
		}
		node = parent
	}
	call := tsx.Parent(node)
	if !ast.IsCallExpression(call) {
		return false
	}
	isArgument := false
	for _, argument := range tsx.Arguments(call) {
		if tsx.Unreparse(argument) == node {
			isArgument = true
			break
		}
	}
	if !isArgument {
		return false
	}
	var declaration *ast.Node
	if signature := typeChecker.GetResolvedSignature(call); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil {
		return false
	}
	packageName, ok := DeclaringPackage(declaration)
	return ok && (packageName == "pino" || packageName == "bunyan")
}

// OptionObject returns the stable constant value of the options argument, or nil.
func OptionObject(argument *ast.Node, checker *checker.Checker) *ast.Node {
	return maintanalysis.StableConstValue(argument, checker, func(reference *ast.Node) bool {
		return readsLoggerValue(reference, checker)
	})
}

// OptionSpread returns the options argument's object literal, or nil.
func OptionSpread(argument *ast.Node, checker *checker.Checker) *ast.Node {
	value := OptionObject(argument, checker)
	if value != nil && ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

func readOption(argument *ast.Node, option string, typeChecker *checker.Checker) OptionValue {
	options := OptionObject(argument, typeChecker)
	if options == nil {
		return unknownOption
	}
	if isUndefinedValue(options, typeChecker) || options.Kind == ast.KindNullKeyword {
		return OptionValue{}
	}
	if !ast.IsObjectLiteralExpression(options) {
		return unknownOption
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, option, &coresyntaxast.EffectivePropertyOptions{
		GuardSpreadGetters: true,
		ResolveSpread: func(expression *ast.Node) *ast.Node {
			return OptionSpread(expression, typeChecker)
		},
		Checker: typeChecker,
	}, 0)
	if unknown {
		return unknownOption
	}
	if property == nil {
		return OptionValue{}
	}
	var value *ast.Node
	if ast.IsPropertyAssignment(property) {
		value = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	} else if ast.IsShorthandPropertyAssignment(property) {
		value = property.Name()
	} else {
		return unknownOption
	}
	// A const can carry the unset value through a shorthand property or another alias.
	resolved := value
	for depth := 0; depth < maxCreationDepth && ast.IsIdentifier(resolved); depth++ {
		initializer := sharedmisc.ConstInitializer(resolved, typeChecker)
		if initializer == nil {
			break
		}
		resolved = initializer
	}
	if isUndefinedValue(resolved, typeChecker) {
		return OptionValue{}
	}
	if option == "redact" && (resolved.Kind == ast.KindNullKeyword || resolved.Kind == ast.KindFalseKeyword) {
		return OptionValue{}
	}
	return OptionValue{Expression: value}
}

func isWritableOrPathType(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return false
	}
	if typ.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) != 0 {
		return true
	}
	return typeChecker.GetPropertyOfType(typ, "write") != nil
}

// Pino treats a destination passed by itself as a stream, so the logger receives its defaults.
func isPinoDestination(argument *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetTypeAtLocation(argument)
	members := []*checker.Type{typ}
	if typ.IsUnion() && typ.Types() != nil {
		members = members[:0]
		for _, member := range typ.Types() {
			if member.Flags()&(checker.TypeFlagsNull|checker.TypeFlagsUndefined) == 0 {
				members = append(members, member)
			}
		}
	}
	if len(members) > 0 {
		everyWritable := true
		for _, member := range members {
			if !isWritableOrPathType(member, typeChecker) {
				everyWritable = false
				break
			}
		}
		if everyWritable {
			return true
		}
	}
	value := OptionObject(argument, typeChecker)
	if value == nil {
		return false
	}
	if ast.IsStringLiteralLike(value) {
		return true
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	binding := coresyntaxast.ImportedMember(tsx.Unreparse(value.Expression()), typeChecker)
	if binding == nil {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	hasExported := binding.Exported != nil
	if binding.Module == "pino" {
		return hasExported && (exported == "destination" || exported == "transport")
	}
	return (binding.Module == "node:fs" || binding.Module == "fs") && hasExported && exported == "createWriteStream"
}

// pino's `child(bindings, options)` takes its options second: the bindings are log fields, not
// options. A pino creation takes them first; a later argument is its destination stream.
func optionArguments(created *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	parameters := tsx.Arguments(created)
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(created.Expression()))
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "child" {
		if library, ok := LoggerLibraryOf(callee, typeChecker); ok && library == "pino" {
			if len(parameters) == 0 {
				return parameters
			}
			return parameters[1:]
		}
		return parameters
	}
	var declaration *ast.Node
	if signature := typeChecker.GetResolvedSignature(created); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil {
		return parameters
	}
	if packageName, ok := DeclaringPackage(declaration); !ok || packageName != "pino" {
		return parameters
	}
	if len(parameters) == 0 {
		return []*ast.Node{}
	}
	first := parameters[0]
	if !(len(parameters) == 1 && isPinoDestination(first, typeChecker)) {
		return []*ast.Node{first}
	}
	return []*ast.Node{}
}

// loggerSearchContext is the TS `LoggerSearchContext`: search is shared by every copy of the
// context, as the TS array is, so it is a pointer to the slice.
type loggerSearchContext struct {
	option      string
	typeChecker *checker.Checker
	search      *[]OptionValue
	callSite    *ast.Node
}

// A child logger inherits its parent's options.
func searchCreation(created *ast.Node, depth int, ctx *loggerSearchContext) {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(created.Expression()))
	child := ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "child"
	configured := false
	for _, argument := range optionArguments(created, ctx.typeChecker) {
		value := readOption(argument, ctx.option, ctx.typeChecker)
		if value.isUndefined() {
			continue
		}
		*ctx.search = append(*ctx.search, value)
		// Pino replaces the inherited redactor when the child supplies its own.
		if ctx.option == "redact" {
			return
		}
		configured = true
	}
	if child {
		searchLogger(tsx.Unreparse(callee.Expression()), depth+1, ctx)
	} else if !configured {
		*ctx.search = append(*ctx.search, OptionValue{})
	}
}

func isLoopStatement(node *ast.Node) bool {
	return ast.IsWhileStatement(node) ||
		ast.IsDoStatement(node) ||
		ast.IsForStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsForOfStatement(node)
}

func shareEnclosingLoop(a *ast.Node, b *ast.Node, limit *ast.Node) bool {
	loop := tsx.FindAncestor(a, func(node *ast.Node) bool { return node != limit && isLoopStatement(node) })
	if loop == nil {
		return false
	}
	return tsx.FindAncestor(b, func(node *ast.Node) bool { return node == loop }) != nil
}

// A private method that nothing in the class references never runs, so its write cannot execute before
// the log site. A method that any code can call is left as a possible earlier write.
func isDormantMethod(writeFn *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if writeFn == nil || !ast.IsMethodDeclaration(writeFn) || !ast.IsIdentifier(writeFn.Name()) {
		return false
	}
	if ast.GetCombinedModifierFlags(writeFn)&ast.ModifierFlagsPrivate == 0 {
		return false
	}
	return len(coresyntaxast.ReferencesOf(writeFn.Name(), tsx.Parent(declaration), typeChecker)) == 0
}

// The initializer and every `this.<name> = ...` write inside the class that may execute before
// `callSite`.
func searchProperty(declaration *ast.Node, depth int, ctx *loggerSearchContext) {
	if initializer := declaration.Initializer(); initializer != nil {
		searchLogger(initializer, depth+1, ctx)
	}
	var callerFn *ast.Node
	if ctx.callSite != nil {
		callerFn = tsx.FindAncestor(ctx.callSite, ast.IsFunctionLike)
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if assignsThisProperty(node, declaration, ctx.typeChecker) {
			if cannotReachCallSite(node, declaration, callerFn, ctx) {
				return
			}
			searchLogger(tsx.Unreparse(node.AsBinaryExpression().Right), depth+1, ctx)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(tsx.Parent(declaration))
}

// assignsThisProperty reports whether node is `this.<name> = ...` writing the property declaration.
func assignsThisProperty(node *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := sharedmisc.UnwrapExpression(tsx.Unreparse(node.AsBinaryExpression().Left))
	if !ast.IsPropertyAccessExpression(target) ||
		sharedmisc.UnwrapExpression(tsx.Unreparse(target.Expression())).Kind != ast.KindThisKeyword {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target.Name())
	return symbol != nil && symbol.ValueDeclaration == declaration
}

// cannotReachCallSite reports whether a property write cannot take effect before the call site: its method is dormant,
// or it runs later in the caller's own body.
func cannotReachCallSite(write *ast.Node, declaration *ast.Node, callerFn *ast.Node, ctx *loggerSearchContext) bool {
	writeFn := tsx.FindAncestor(write, ast.IsFunctionLike)
	if isDormantMethod(writeFn, declaration, ctx.typeChecker) {
		return true
	}
	return ctx.callSite != nil &&
		callerFn != nil &&
		writeFn == callerFn &&
		tsx.Start(ast.GetSourceFileOfNode(write), write) > ctx.callSite.End() &&
		!shareEnclosingLoop(write, ctx.callSite, callerFn)
}

func typeCanBeUndefined(typ *checker.Type) bool {
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsUndefined|checker.TypeFlagsVoid) != 0 {
		return true
	}
	if !typ.IsUnion() {
		return false
	}
	for _, member := range typ.Types() {
		if typeCanBeUndefined(member) {
			return true
		}
	}
	return false
}

func propertyCanBeUndefined(propertySymbol *ast.Symbol, property *ast.Node, typeChecker *checker.Checker) bool {
	if propertySymbol == nil || property == nil {
		return true
	}
	if ast.IsPropertyAssignment(property) {
		return typeCanBeUndefined(typeChecker.GetTypeAtLocation(property.Initializer()))
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return typeCanBeUndefined(typeChecker.GetTypeAtLocation(property.Name()))
	}
	return propertySymbol.Flags&ast.SymbolFlagsOptional != 0 || typeCanBeUndefined(typeChecker.GetTypeAtLocation(property))
}

// `const { logger } = deps`: the property of the object type the destructured value has. A source
// whose logger property is not a visible object-literal property may hold a configured logger.
func searchBinding(element *ast.Node, option string, typeChecker *checker.Checker, depth int, search *[]OptionValue) {
	holder := element.Parent.Parent
	// A destructured parameter, like a parameter, is a logger whose creation is not visible.
	if ast.IsParameterDeclaration(holder) {
		*search = append(*search, OptionValue{})
		if initializer := element.Initializer(); initializer != nil {
			searchLogger(initializer, depth+1, &loggerSearchContext{option: option, typeChecker: typeChecker, search: search})
		}
		return
	}
	bindingElement := element.AsBindingElement()
	var key string
	hasKey := false
	if bindingElement.PropertyName != nil {
		key, hasKey = coresyntaxast.StaticPropertyName(bindingElement.PropertyName, typeChecker)
	} else {
		key, hasKey = tsx.Text(ast.GetSourceFileOfNode(element), element.Name()), true
	}
	var source *ast.Node
	if ast.IsVariableDeclaration(holder) {
		source = holder.Initializer()
	}
	var propertySymbol *ast.Symbol
	if hasKey && source != nil && bindingElement.DotDotDotToken == nil && ast.IsObjectBindingPattern(element.Parent) {
		propertySymbol = typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(source), key)
	}
	var property *ast.Node
	if propertySymbol != nil {
		property = propertySymbol.ValueDeclaration
	}
	if element.Initializer() != nil && propertyCanBeUndefined(propertySymbol, property, typeChecker) {
		searchLogger(element.Initializer(), depth+1, &loggerSearchContext{option: option, typeChecker: typeChecker, search: search})
	}
	if source == nil ||
		holder.Parent.Flags&ast.NodeFlagsConst == 0 ||
		property == nil ||
		!(ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) {
		if element.Initializer() == nil || property != nil {
			*search = append(*search, unknownOption)
		}
		return
	}
	if element.Initializer() != nil &&
		ast.IsPropertyAssignment(property) &&
		isUndefinedValue(sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer())), typeChecker) {
		return
	}
	searchDeclaration(property, depth+1, &loggerSearchContext{option: option, typeChecker: typeChecker, search: search})
}

func searchDeclaration(declaration *ast.Node, depth int, ctx *loggerSearchContext) {
	if depth > maxCreationDepth {
		*ctx.search = append(*ctx.search, unknownOption)
		return
	}
	if ast.IsVariableDeclaration(declaration) {
		// A `let` or `var` logger may be replaced later.
		if declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			*ctx.search = append(*ctx.search, unknownOption)
		} else if initializer := declaration.Initializer(); initializer != nil {
			searchLogger(initializer, depth+1, ctx)
		} else {
			*ctx.search = append(*ctx.search, OptionValue{})
		}
	} else if ast.IsPropertyDeclaration(declaration) {
		searchProperty(declaration, depth, ctx)
	} else if ast.IsBindingElement(declaration) {
		searchBinding(declaration, ctx.option, ctx.typeChecker, depth, ctx.search)
	} else if ast.IsPropertyAssignment(declaration) || ast.IsExportAssignment(declaration) {
		var value *ast.Node
		if ast.IsPropertyAssignment(declaration) {
			value = declaration.Initializer()
		} else {
			value = declaration.AsExportAssignment().Expression
		}
		searchLogger(tsx.Unreparse(value), depth+1, ctx)
	} else if ast.IsShorthandPropertyAssignment(declaration) {
		var value *ast.Node
		if symbol := ctx.typeChecker.GetShorthandAssignmentValueSymbol(declaration); symbol != nil {
			value = symbol.ValueDeclaration
		}
		if value != nil {
			searchDeclaration(value, depth+1, ctx)
		} else {
			*ctx.search = append(*ctx.search, OptionValue{})
		}
	} else {
		*ctx.search = append(*ctx.search, OptionValue{})
	}
}

func searchLogger(receiver *ast.Node, depth int, ctx *loggerSearchContext) {
	if depth > maxCreationDepth {
		*ctx.search = append(*ctx.search, unknownOption)
		return
	}
	logger := sharedmisc.UnwrapExpression(receiver)
	if ast.IsCallExpression(logger) || ast.IsNewExpression(logger) {
		searchCreation(logger, depth, ctx)
		return
	}
	// Either branch may be the logger in use.
	if ast.IsConditionalExpression(logger) {
		conditional := logger.AsConditionalExpression()
		searchLogger(tsx.Unreparse(conditional.WhenTrue), depth+1, ctx)
		searchLogger(tsx.Unreparse(conditional.WhenFalse), depth+1, ctx)
		return
	}
	var name *ast.Node
	if ast.IsIdentifier(logger) {
		name = logger
	} else if ast.IsPropertyAccessExpression(logger) {
		name = logger.Name()
	}
	var symbol *ast.Symbol
	if name != nil {
		symbol = ctx.typeChecker.GetSymbolAtLocation(name)
	}
	// An imported logger: its creation in the exporting module.
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = ctx.typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration != nil {
		searchDeclaration(declaration, depth, ctx)
	} else {
		*ctx.search = append(*ctx.search, OptionValue{})
	}
}

// LoggerOptionValues is the option value of each possible creation of the logger. A known missing
// option is preserved separately from a creation whose options are opaque.
func LoggerOptionValues(receiver *ast.Node, option string, checker *checker.Checker) []OptionValue {
	search := []OptionValue{}
	searchLogger(receiver, 0, &loggerSearchContext{option: option, typeChecker: checker, search: &search, callSite: receiver})
	return search
}

// CreatedWithOption reports whether a creation of this logger may have set the option.
func CreatedWithOption(receiver *ast.Node, option string, checker *checker.Checker) bool {
	for _, value := range LoggerOptionValues(receiver, option, checker) {
		if !value.isUndefined() {
			return true
		}
	}
	return false
}
