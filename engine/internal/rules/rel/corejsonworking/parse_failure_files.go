// Port of lib/reliability/parse-failure-files.ts.

// Find writes that can replace a file, including writes through supported wrappers.
package corejsonworking

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreboundary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var copyMethods = map[string]bool{
	"copy":         true,
	"copyFile":     true,
	"copyFileSync": true,
	"copySync":     true,
	"cp":           true,
	"cpSync":       true,
	"move":         true,
	"moveSync":     true,
	"rename":       true,
	"renameSync":   true,
}

var (
	fsExtraWrite     = jsre.MustCompile(`^(?:write|output)(?:Json|JSON|File)(?:Sync)?$`, "")
	flagKeepsContent = jsre.MustCompile(`(?:^[ar])|x`, "")
)

// The `fs.constants` bits of node:fs a copy mode can hold.
const (
	copyFileExclusive   = 1
	copyFileClone       = 2
	copyFileCloneForced = 4
	validCopyModeBits   = copyFileExclusive | copyFileClone | copyFileCloneForced
)

func prototypeMayInheritOptions(initializer *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrapped(initializer)
	// A null prototype cannot supply options, and JavaScript ignores primitive prototype initializers.
	return value.Kind != ast.KindNullKeyword &&
		value.Kind != ast.KindTrueKeyword &&
		value.Kind != ast.KindFalseKeyword &&
		!ast.IsStringLiteralLike(value) &&
		!ast.IsNumericLiteral(value) &&
		!ast.IsBigIntLiteral(value) &&
		!coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

func resolveOptions(options *ast.Node, scan *model.Scan) *ast.Node {
	value := unwrapped(options)
	if ast.IsIdentifier(value) {
		declaration := firstDeclaration(scan.Checker.GetSymbolAtLocation(value))
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!ast.IsIdentifier(declaration.Name()) ||
			!coresyntaxast.IsConstDeclaration(declaration) ||
			declaration.Initializer() == nil ||
			ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) ||
			declaration.End() > startOf(value) {
			return nil
		}
		for _, use := range coreboundary.ReferencesOf(declaration, declaration.Name(), scan, ast.GetSourceFileOfNode(declaration).AsNode()) {
			if use != value {
				return nil
			}
		}
		value = unwrapped(declaration.Initializer())
	}
	if ast.IsObjectLiteralExpression(value) {
		for _, property := range value.Properties() {
			if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
				continue
			}
			if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "__proto__" &&
				prototypeMayInheritOptions(property.Initializer(), scan.Checker) {
				return nil
			}
		}
	}
	return value
}

// `flag: 'wx'` creates the file only when it is missing and `'a'` or `'r+'` keep what is there.
func canReplaceWithOptions(options *ast.Node, stream bool, scan *model.Scan) bool {
	if options == nil {
		return true
	}
	value := resolveOptions(options, scan)
	if value == nil {
		return false
	}
	if value.Kind == ast.KindNullKeyword || (!stream && ast.IsStringLiteralLike(value)) {
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	if stream {
		descriptor, descriptorUnknown := coresyntaxast.EffectiveProperty(value, "fd", nil, 0)
		if (descriptor != nil || descriptorUnknown) &&
			(descriptorUnknown ||
				!ast.IsPropertyAssignment(descriptor) ||
				unwrapped(descriptor.Initializer()).Kind != ast.KindNullKeyword) {
			return false
		}
	}
	key := "flag"
	if stream {
		key = "flags"
	}
	property, propertyUnknown := coresyntaxast.EffectiveProperty(value, key, nil, 0)
	if property == nil && !propertyUnknown {
		return true
	}
	if propertyUnknown || !ast.IsPropertyAssignment(property) {
		return false
	}
	flag := unwrapped(property.Initializer())
	return ast.IsStringLiteralLike(flag) && !flagKeepsContent.Test(flag.Text())
}

func canReplaceWithCp(options *ast.Node, scan *model.Scan) bool {
	if options == nil || coresyntaxast.IsUnshadowedGlobal(unwrapped(options), "undefined", scan.Checker) {
		return true
	}
	value := resolveOptions(options, scan)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	filter, filterUnknown := coresyntaxast.EffectiveProperty(value, "filter", nil, 0)
	if filter != nil || filterUnknown {
		return false
	}
	force, forceUnknown := coresyntaxast.EffectiveProperty(value, "force", nil, 0)
	if force == nil && !forceUnknown {
		return true
	}
	return !forceUnknown &&
		ast.IsPropertyAssignment(force) &&
		unwrapped(force.Initializer()).Kind == ast.KindTrueKeyword
}

// copyMode returns the mode bits and false where the TS returns undefined.
func copyMode(mode *ast.Node, typeChecker *checker.Checker) (int, bool) {
	value := unwrapped(mode)
	if value == nil || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return 0, true
	}
	if ast.IsNumericLiteral(value) {
		number, isNumber := jskit.ToNumber(value.Text())
		if isNumber && number == float64(int(number)) && number >= 0 && number <= validCopyModeBits {
			return int(number), true
		}
		return 0, false
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindBarToken {
		left, leftKnown := copyMode(tsx.Unreparse(value.AsBinaryExpression().Left), typeChecker)
		right, rightKnown := copyMode(tsx.Unreparse(value.AsBinaryExpression().Right), typeChecker)
		if leftKnown && rightKnown {
			return left | right, true
		}
		return 0, false
	}
	if !coreresource.IsAccess(value) {
		return 0, false
	}
	target := coreboundary.ExportOf(expressionOf(value), typeChecker)
	if target == nil || !coreboundary.IsFsModule(target.Module) || target.Name != "constants" {
		return 0, false
	}
	name, _ := coresyntaxast.StaticMemberName(value)
	switch name {
	case "COPYFILE_EXCL":
		return copyFileExclusive, true
	case "COPYFILE_FICLONE":
		return copyFileClone, true
	case "COPYFILE_FICLONE_FORCE":
		return copyFileCloneForced, true
	}
	return 0, false
}

func canReplaceWithMove(options *ast.Node, scan *model.Scan) bool {
	if options == nil {
		return false
	}
	value := resolveOptions(options, scan)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	overwrite, overwriteUnknown := coresyntaxast.EffectiveProperty(value, "overwrite", nil, 0)
	return overwrite != nil &&
		!overwriteUnknown &&
		ast.IsPropertyAssignment(overwrite) &&
		unwrapped(overwrite.Initializer()).Kind == ast.KindTrueKeyword
}

func canReplaceWithCopy(module string, name string, options *ast.Node, scan *model.Scan) bool {
	if name == "copyFile" || name == "copyFileSync" {
		mode, known := copyMode(options, scan.Checker)
		return known && mode&copyFileExclusive == 0
	}
	if name == "cp" || name == "cpSync" {
		return canReplaceWithCp(options, scan)
	}
	if name == "move" || name == "moveSync" {
		return module == "fs-extra" && canReplaceWithMove(options, scan)
	}
	return copyMethods[name]
}

// The argument holding the path a call replaces; false where the TS returns undefined.
func directWriteIndex(call *ast.Node, scan *model.Scan) (int, bool) {
	target := coreboundary.ExportOf(expressionOf(call), scan.Checker)
	if target == nil {
		return 0, false
	}
	module, name := target.Module, target.Name
	if module == "write-file-atomic" {
		if name == "default" || name == "*" || name == "sync" {
			return 0, true
		}
		return 0, false
	}
	if !coreboundary.IsFsModule(module) {
		return 0, false
	}
	callbackOnly := module == "fs" && (name == "writeFile" || name == "copyFile" || name == "cp") && len(tsx.Arguments(call)) == 3
	var options *ast.Node
	if !callbackOnly {
		options = argumentAt(call, 2)
	}
	if name == "writeFile" || name == "writeFileSync" {
		if canReplaceWithOptions(options, false, scan) {
			return 0, true
		}
		return 0, false
	}
	if name == "createWriteStream" {
		if canReplaceWithOptions(argumentAt(call, 1), true, scan) {
			return 0, true
		}
		return 0, false
	}
	if canReplaceWithCopy(module, name, options, scan) {
		return 1, true
	}
	if module == "fs-extra" && fsExtraWrite.Test(name) {
		return 0, true
	}
	return 0, false
}

func isCopy(call *ast.Node, typeChecker *checker.Checker) bool {
	target := coreboundary.ExportOf(expressionOf(call), typeChecker)
	return target != nil && coreboundary.IsFsModule(target.Module) && copyMethods[target.Name]
}

func calledFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := unwrapped(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	declaration := firstDeclaration(symbol)
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		if declaration.Body() != nil {
			return declaration
		}
		return nil
	}
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) {
		return nil
	}
	initializer := unwrapped(declaration.Initializer())
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return initializer
	}
	return nil
}

// The parameter a path inside `fn` is: the parameter itself, a `const` holding it, `realpathSync(it)`,
// `path.resolve(it)`, or a conditional choosing between those. The second result is false where the TS returns
// undefined.
func parameterIndex(expression *ast.Node, fn *ast.Node, scan *model.Scan, depth int) (int, bool) {
	value := unwrapped(expression)
	if value == nil || depth > coreboundary.MaxDepth {
		return 0, false
	}
	if ast.IsAwaitExpression(value) {
		return parameterIndex(value.Expression(), fn, scan, depth+1)
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		chosen, chosenKnown := parameterIndex(conditional.WhenTrue, fn, scan, depth+1)
		other, otherKnown := parameterIndex(conditional.WhenFalse, fn, scan, depth+1)
		if chosenKnown == otherKnown && (!chosenKnown || chosen == other) {
			return chosen, chosenKnown
		}
		return 0, false
	}
	if ast.IsCallExpression(value) {
		target := coreboundary.ExportOf(expressionOf(value), scan.Checker)
		resolves := target != nil &&
			((target.Module == "path" && (target.Name == "resolve" || target.Name == "normalize")) ||
				(coreboundary.IsFsModule(target.Module) && (target.Name == "realpath" || target.Name == "realpathSync")))
		if resolves && len(tsx.Arguments(value)) == 1 {
			return parameterIndex(tsx.Arguments(value)[0], fn, scan, depth+1)
		}
		return 0, false
	}
	if !ast.IsIdentifier(value) {
		return 0, false
	}
	declaration := firstDeclaration(scan.Checker.GetSymbolAtLocation(value))
	if declaration == nil {
		return 0, false
	}
	if ast.IsParameterDeclaration(declaration) {
		if declaration.Parent == fn && coreboundary.StableParameter(declaration, scan) {
			return indexOfNode(tsx.Parameters(fn), declaration), true
		}
		return 0, false
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration) {
		return parameterIndex(declaration.Initializer(), fn, scan, depth+1)
	}
	return 0, false
}

// The parameters a function in the program replaces the file at, such as a `writeFileAtomic(filename, text)` helper.
func wrapperIndexes(fn *ast.Node, scan *model.Scan) []int {
	if cached, found := scan.Wrappers.Get(fn); found {
		return cached
	}
	indexes := []int{}
	scan.Wrappers.Set(fn, indexes)
	if fn.Body() != nil {
		coresyntaxast.ForEachExecutedNode(fn.Body(), func(node *ast.Node) {
			if !ast.IsCallExpression(node) || !directBodyCall(node, fn, scan.Checker) {
				return
			}
			argument, hasArgument := directWriteIndex(node, scan)
			if !hasArgument {
				return
			}
			index, known := parameterIndex(argumentAt(node, argument), fn, scan, 0)
			if known && index >= 0 && !containsInt(indexes, index) {
				indexes = append(indexes, index)
			}
		})
	}
	scan.Wrappers.Set(fn, indexes)
	return indexes
}

func containsInt(list []int, value int) bool {
	for _, member := range list {
		if member == value {
			return true
		}
	}
	return false
}

func writtenPaths(call *ast.Node, scan *model.Scan) []*ast.Node {
	if hasSpreadArgument(call) {
		return nil
	}
	if index, known := directWriteIndex(call, scan); known {
		return argumentSlice(call, index)
	}
	fn := calledFunction(call, scan.Checker)
	if fn == nil {
		return nil
	}
	paths := []*ast.Node{}
	for _, wrapped := range wrapperIndexes(fn, scan) {
		paths = append(paths, argumentSlice(call, wrapped)...)
	}
	return paths
}

// argumentSlice is `call.arguments.slice(index, index + 1)`.
func argumentSlice(call *ast.Node, index int) []*ast.Node {
	if argument := argumentAt(call, index); argument != nil {
		return []*ast.Node{argument}
	}
	return nil
}

func isProcessExit(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := unwrapped(call.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return (name == "exit" || name == "abort") &&
		coresyntaxast.IsUnshadowedGlobal(unwrapped(callee.Expression()), "process", typeChecker)
}

// target is the optional third argument; nil when omitted.
func mayExit(statement *ast.Node, typeChecker *checker.Checker, target *ast.Node) bool {
	exits := false
	coresyntaxast.ForEachExecutedNode(statement, func(node *ast.Node) {
		// An enclosing return, throw, or exit call evaluates its operands before exiting.
		if target != nil && (node.Pos() >= target.Pos() || coreresource.Within(target, node)) {
			return
		}
		if ast.IsReturnStatement(node) {
			// A function invoked while evaluating this expression can return without stopping the caller.
			owner := tsx.FindAncestor(node, coreboundary.IsFunctionNode)
			if owner == nil || !coreresource.Within(owner, statement) || (target != nil && coreresource.Within(target, owner)) {
				exits = true
			}
		} else if ast.IsThrowStatement(node) ||
			ast.IsBreakStatement(node) ||
			ast.IsContinueStatement(node) ||
			(ast.IsCallExpression(node) && isProcessExit(node, typeChecker)) {
			exits = true
		}
	})
	return exits
}

func directBodyCall(call *ast.Node, owner *ast.Node, typeChecker *checker.Checker) bool {
	body := owner.Body()
	if body == nil || !ast.IsBlock(body) {
		return false
	}
	expression := coreboundary.Outermost(call)
	if ast.IsAwaitExpression(tsx.Parent(expression)) {
		expression = coreboundary.Outermost(tsx.Parent(expression))
	}
	statement := tsx.Parent(expression)
	if !ast.IsExpressionStatement(statement) || tsx.Parent(statement) != body {
		return false
	}
	for _, earlier := range tsx.Statements(body) {
		if earlier.Pos() >= statement.Pos() {
			continue
		}
		if !((ast.IsVariableStatement(earlier) || ast.IsExpressionStatement(earlier)) && !mayExit(earlier, typeChecker, nil)) {
			return false
		}
	}
	return true
}

func collectWrites(scan *model.Scan) []*model.Write {
	writes := []*model.Write{}
	relmisc.WalkNodes(scan.SourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		for _, path := range writtenPaths(node, scan) {
			keys := jskit.NewSet(coreboundary.PathKeys(path, scan, false, 0)...)
			if keys.Len() > 0 {
				writes = append(writes, &model.Write{Call: node, Path: path, Keys: keys})
			}
		}
		return false
	}, nil)
	return writes
}
