package coreboundary

// File text split on a literal '\n' keeps the '\r' of every CRLF line ending, which can change the result of an exact comparison
// (`=== '## [Unreleased]'`, `endsWith`, a `$`-anchored regex, `lines.indexOf(...)`) in a file checked out
// with CRLF endings. LF-only files behave as intended.
import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	boundary "github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type fsModule string

const (
	nodeFS           fsModule = "fs"
	nodeFSPromises   fsModule = "fs/promises"
	maxFollowDepth            = 4
	maxDerivedArrays          = 8
)

var literalEndPattern = jsre.MustCompile(`^\^?[^\\^$.*+?()[\]{}|\r\n]+\$$`, "")
var fixedIndexPattern = jsre.MustCompile(`^(?:0|[1-9]\d*)$`, "")
var multilineOrDotAll = jsre.MustCompile(`[ms]`, "")

// The node whose parent shows how a value is used, past parentheses, as, ! and satisfies.
func outermost(node *ast.Node) *ast.Node {
	for {
		parent := tsx.Parent(node)
		switch parent.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression, ast.KindSatisfiesExpression, ast.KindTypeAssertionExpression:
			node = parent
		default:
			return node
		}
	}
}

func constInitializer(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	binding := boundary.IdentifierBinding(identifier, typeChecker)
	if binding == nil || len(binding.Declarations) == 0 {
		return nil
	}
	declaration := binding.Declarations[0]
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration) {
		return tsx.Unreparse(declaration.Initializer())
	}
	return nil
}

// A string literal, or a const bound to one.
func staticString(expression *ast.Node, typeChecker *checker.Checker, depth int) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return "", false
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsIdentifier(value) && depth < maxFollowDepth {
		return staticString(constInitializer(value, typeChecker), typeChecker, depth+1)
	}
	return "", false
}

// A literal a CRLF line can never equal: one without a '\r' of its own. The empty string is left out because the
// element after a final line break is ” in a CRLF file too, so line === ” and lines.indexOf(”) still match.
func lineLiteral(expression *ast.Node, scan *boundary.Scan) string {
	text, _ := staticString(expression, scan.Checker, 0)
	if strings.Contains(text, "\r") {
		return ""
	}
	return text
}

// Match a nonempty literal suffix with an end anchor, optionally anchored at the start as well.
func endAnchoredRegex(expression *ast.Node, scan *boundary.Scan, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) && depth < maxFollowDepth {
		return endAnchoredRegex(constInitializer(value, scan.Checker), scan, depth+1)
	}
	if !ast.IsRegularExpressionLiteral(value) {
		return false
	}
	text := value.Text()
	separator := strings.LastIndexByte(text, '/')
	// The delimiters are ASCII, so byte offsets preserve the source and flags.
	if separator == 0 {
		return false
	}
	source := text[1:separator]
	flags := text[separator+1:]
	return !multilineOrDotAll.Test(flags) && literalEndPattern.Test(source)
}

func asFsModule(name string) fsModule {
	if name == "fs" || name == "fs/promises" {
		return fsModule(name)
	}
	return ""
}

// fs, fs/promises and fs.promises as an import, a require or a const alias of one.
func fsModuleOf(expression *ast.Node, typeChecker *checker.Checker) fsModule {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		binding := coresyntaxast.ResolveImportedBinding(value, typeChecker, nil)
		if binding == nil || binding.Exported == nil {
			return ""
		}
		if binding.Module == "fs" && *binding.Exported == "promises" {
			return nodeFSPromises
		}
		if *binding.Exported == "*" || *binding.Exported == "default" {
			return asFsModule(binding.Module)
		}
		return ""
	}
	if ast.IsCallExpression(value) {
		arguments := tsx.Arguments(value)
		if len(arguments) != 1 || !ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) {
			return ""
		}
		if coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(value.Expression()), "require", typeChecker) {
			return asFsModule(securitybindings.ModuleName(tsx.Unreparse(arguments[0]).Text()))
		}
		return ""
	}
	if coreresource.IsAccess(value) {
		name, _ := coresyntaxast.StaticMemberName(value)
		if name == "promises" && fsModuleOf(value.Expression(), typeChecker) == nodeFS {
			return nodeFSPromises
		}
	}
	return ""
}

func readKind(call *ast.Node, typeChecker *checker.Checker) string {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	var module fsModule
	var name string
	if ast.IsIdentifier(callee) {
		binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
		if binding != nil && binding.Exported != nil {
			module = asFsModule(binding.Module)
			name = *binding.Exported
		}
	} else if coreresource.IsAccess(callee) {
		module = fsModuleOf(callee.Expression(), typeChecker)
		name, _ = coresyntaxast.StaticMemberName(callee)
	}
	if module == nodeFS && name == "readFileSync" {
		return "sync"
	}
	if module == nodeFS && name == "readFile" {
		return "callback"
	}
	if module == nodeFSPromises && name == "readFile" {
		return "promise"
	}
	return ""
}

func isTextEncoding(encoding string) bool {
	switch jskit.ToLowerCase(encoding) {
	case "utf8", "utf-8", "utf16le", "utf-16le", "ucs2", "ucs-2", "latin1", "binary", "ascii":
		return true
	}
	return false
}

func isDefaultEncoding(encoding *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(encoding)
	return value == nil || value.Kind == ast.KindNullKeyword || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

func readEncoding(call *ast.Node, typeChecker *checker.Checker) string {
	options := sharedmisc.UnwrapExpression(astkit.Argument(call, 1))
	encoding := options
	if options != nil && ast.IsObjectLiteralExpression(options) {
		property, unknown := coresyntaxast.EffectiveProperty(options, "encoding", nil, 0)
		if unknown {
			return ""
		}
		encoding = nil
		if property == nil {
			if namesPrototype(options) {
				return ""
			}
		} else if ast.IsPropertyAssignment(property) {
			encoding = tsx.Unreparse(property.Initializer())
		} else if ast.IsShorthandPropertyAssignment(property) {
			encoding = property.Name()
		} else {
			return ""
		}
	}
	name, known := staticString(encoding, typeChecker, 0)
	if isTextEncoding(name) {
		return "text"
	}
	if (known && name == "") || isDefaultEncoding(encoding, typeChecker) {
		return "buffer"
	}
	return ""
}

// namesPrototype reports whether an object literal sets `__proto__`, which can supply an encoding of its own.
func namesPrototype(object *ast.Node) bool {
	for _, member := range object.Properties() {
		if ast.IsSpreadAssignment(member) {
			continue
		}
		if name, _ := coresyntaxast.StaticPropertyName(member.Name(), nil); name == "__proto__" {
			return true
		}
	}
	return false
}

// The call of method on receiver: receiver.method(...) or receiver['method'](...).
func methodCall(receiver *ast.Node, method func(string) bool) *ast.Node {
	outer := outermost(receiver)
	access := tsx.Parent(outer)
	if !coreresource.IsAccess(access) || tsx.Unreparse(access.Expression()) != outer {
		return nil
	}
	name, known := coresyntaxast.StaticMemberName(access)
	if !known || (method != nil && !method(name)) {
		return nil
	}
	call := tsx.Parent(access)
	if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access {
		return call
	}
	return nil
}

func crlfLineSplitMethodName(call *ast.Node) string {
	name, _ := coresyntaxast.StaticMemberName(tsx.Unreparse(call.Expression()))
	return name
}

func decodedRead(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	conversion := methodCall(value, func(name string) bool { return name == "toString" })
	if conversion == nil || len(tsx.Arguments(conversion)) > 1 {
		return nil
	}
	codec := astkit.Argument(conversion, 0)
	codecValue := sharedmisc.UnwrapExpression(codec)
	if codecValue == nil || coresyntaxast.IsUnshadowedGlobal(codecValue, "undefined", typeChecker) {
		return conversion
	}
	if name, _ := staticString(codec, typeChecker, 0); isTextEncoding(name) {
		return conversion
	}
	return nil
}

func crlfHasAsterisk(function *ast.Node) bool {
	if ast.IsFunctionDeclaration(function) {
		return function.AsFunctionDeclaration().AsteriskToken != nil
	}
	return function.AsFunctionExpression().AsteriskToken != nil
}

// Text comes from a synchronous read, the awaited promise (including const aliases), or a successful read callback.
func readText(call *ast.Node, scan *boundary.Scan) []*ast.Node {
	kind := readKind(call, scan.Checker)
	if kind == "" {
		return nil
	}
	encoding := readEncoding(call, scan.Checker)
	if kind == "callback" {
		arguments := tsx.Arguments(call)
		if encoding != "text" || len(arguments) != 3 || slices.ContainsFunc(arguments, ast.IsSpreadElement) {
			return nil
		}
		callback := localFunction(arguments[2], scan)
		if callback == nil || (!ast.IsArrowFunction(callback) && crlfHasAsterisk(callback)) {
			return nil
		}
		// A default initializer supplies text on failure, when Node omits the data argument.
		parameters := boundary.RuntimeParameters(callback)
		if len(parameters) > 1 && parameters[1].Initializer() != nil {
			return nil
		}
		return parameterReferences(callback, 1, scan)
	}
	var values []*ast.Node
	if kind == "promise" {
		for _, value := range sameValues(call, scan) {
			awaited := tsx.Parent(outermost(value))
			if ast.IsAwaitExpression(awaited) {
				values = append(values, awaited)
			}
		}
	} else {
		values = []*ast.Node{call}
	}
	if encoding == "text" {
		return values
	}
	if encoding != "buffer" {
		return nil
	}
	var decoded []*ast.Node
	for _, value := range values {
		if text := decodedRead(value, scan.Checker); text != nil {
			decoded = append(decoded, text)
		}
	}
	return decoded
}

func isWritten(reference *ast.Node) bool {
	return ast.IsAssignmentTarget(outermost(reference))
}

func isFunctionValue(node *ast.Node) bool {
	return node != nil && (ast.IsArrowFunction(node) || ast.IsFunctionExpression(node))
}

// An inline callback, or a function declared in this file that a name refers to.
func localFunction(expression *ast.Node, scan *boundary.Scan) *boundary.LocalFunction {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return nil
	}
	if isFunctionValue(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := scan.Checker.GetSymbolAtLocation(value)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.GetSourceFileOfNode(declaration).FileName() != scan.SourceFile.FileName() {
			return nil
		}
		if ast.IsFunctionDeclaration(declaration) && declaration.Body() != nil {
			if name := declaration.Name(); name != nil && slices.ContainsFunc(boundary.References(name, declaration, scan.SourceFile.AsNode(), scan), isWritten) {
				return nil
			}
			return declaration
		}
		if ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration) {
			initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
			if isFunctionValue(initializer) {
				return initializer
			}
			return nil
		}
	}
	return nil
}

// The references of a simple, never reassigned parameter.
func parameterReferences(function *boundary.LocalFunction, index int, scan *boundary.Scan) []*ast.Node {
	parameters := boundary.RuntimeParameters(function)
	if index >= len(parameters) {
		return nil
	}
	parameter := parameters[index]
	if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
		return nil
	}
	found := boundary.References(parameter.Name(), parameter, function, scan)
	if slices.ContainsFunc(found, isWritten) {
		return nil
	}
	return found
}

func returningFunction(outer *ast.Node) *boundary.LocalFunction {
	parent := tsx.Parent(outer)
	if ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == outer {
		return parent
	}
	if !ast.IsReturnStatement(parent) {
		return nil
	}
	candidate := tsx.FindAncestor(parent, ast.IsFunctionLike)
	if candidate == nil || (!ast.IsFunctionDeclaration(candidate) && !isFunctionValue(candidate)) {
		return nil
	}
	// A generator call returns the suspended generator, never the value in its return statement.
	if !ast.IsArrowFunction(candidate) && crlfHasAsterisk(candidate) {
		return nil
	}
	if boundary.HasAbruptFinallyOverride(parent, candidate) {
		return nil
	}
	return candidate
}

// A returned value can only be tied to a single direct call. Passing the function as a value
// permits another invocation, such as a file-read callback whose return value is discarded.
func soleDirectCall(function *boundary.LocalFunction, scan *boundary.Scan) *ast.Node {
	var name *ast.Node
	declaration := function
	if ast.IsFunctionDeclaration(function) {
		name = function.Name()
	} else {
		holder := tsx.Parent(outermost(function))
		if ast.IsVariableDeclaration(holder) && ast.IsIdentifier(holder.Name()) && coresyntaxast.IsConstDeclaration(holder) {
			name = holder.Name()
			declaration = holder
		}
	}
	if name == nil {
		return nil
	}
	var call *ast.Node
	for _, reference := range boundary.References(name, declaration, scan.SourceFile.AsNode(), scan) {
		outer := outermost(reference)
		parent := tsx.Parent(outer)
		if call != nil || !ast.IsCallExpression(parent) || tsx.Unreparse(parent.Expression()) != outer {
			return nil
		}
		call = parent
	}
	return call
}

// Where the same value shows up next: the references of a const it initializes, the parameter of a function in
// this file it is passed to, and the calls of a function in this file that returns it.
func nextValues(value *ast.Node, scan *boundary.Scan, seen map[*ast.Node]bool) []*ast.Node {
	outer := outermost(value)
	parent := tsx.Parent(outer)
	if ast.IsVariableDeclaration(parent) {
		if tsx.Unreparse(parent.Initializer()) != outer || !ast.IsIdentifier(parent.Name()) || !coresyntaxast.IsConstDeclaration(parent) {
			return nil
		}
		if seen[parent] {
			return nil
		}
		seen[parent] = true
		return boundary.References(parent.Name(), parent, scan.SourceFile.AsNode(), scan)
	}
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) != outer {
		function := localFunction(parent.Expression(), scan)
		arguments := tsx.Arguments(parent)
		index := slices.IndexFunc(arguments, func(argument *ast.Node) bool { return tsx.Unreparse(argument) == outer })
		if index < 0 || slices.ContainsFunc(arguments[:index], ast.IsSpreadElement) || function == nil {
			return nil
		}
		parameters := boundary.RuntimeParameters(function)
		if index >= len(parameters) || seen[parameters[index]] {
			return nil
		}
		seen[parameters[index]] = true
		return parameterReferences(function, index, scan)
	}
	function := returningFunction(outer)
	if function == nil || seen[function] {
		return nil
	}
	seen[function] = true
	if call := soleDirectCall(function, scan); call != nil {
		return []*ast.Node{call}
	}
	return nil
}

func sameValues(root *ast.Node, scan *boundary.Scan) []*ast.Node {
	type item struct {
		value *ast.Node
		depth int
	}
	var found []*ast.Node
	seen := make(map[*ast.Node]bool)
	pending := []item{{root, 0}}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		found = append(found, current.value)
		if current.depth >= maxFollowDepth {
			continue
		}
		for _, value := range nextValues(current.value, scan, seen) {
			pending = append(pending, item{value, current.depth + 1})
		}
	}
	return found
}

// Number(text) >>> 0 truncates fractions and wraps at 2^32.
func splitLimit(text string) int {
	number, valid := jskit.ToNumber(text)
	if !valid || math.IsInf(number, 0) || math.IsNaN(number) {
		return 0
	}
	return int(uint32(int64(math.Mod(math.Trunc(number), 1<<32))))
}

// text.split('\n'), also after trim(), trimEnd() or trimStart().
func newlineSplit(text *ast.Node, scan *boundary.Scan) *ast.Node {
	for call := methodCall(text, nil); call != nil; call = methodCall(call, nil) {
		switch crlfLineSplitMethodName(call) {
		case "split":
			count := sharedmisc.UnwrapExpression(astkit.Argument(call, 1))
			if count != nil && (!ast.IsNumericLiteral(count) || splitLimit(count.Text()) == 0) {
				return nil
			}
			if separator, _ := staticString(astkit.Argument(call, 0), scan.Checker, 0); separator == "\n" {
				return call
			}
			return nil
		case "toString":
			if len(tsx.Arguments(call)) != 0 {
				return nil
			}
		case "trim", "trimEnd", "trimStart":
		default:
			return nil
		}
	}
	return nil
}

// The exact comparison a line takes part in, if any.
func exactComparison(line *ast.Node, scan *boundary.Scan, eachLine bool) *ast.Node {
	outer := outermost(line)
	parent := tsx.Parent(outer)
	literal := func(expression *ast.Node) bool { return lineLiteral(expression, scan) != "" }
	if ast.IsBinaryExpression(parent) && coreresource.IsEqualityOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
		binary := parent.AsBinaryExpression()
		other := tsx.Unreparse(binary.Left)
		if other == outer {
			other = tsx.Unreparse(binary.Right)
		}
		if literal(other) {
			return parent
		}
		if eachLine {
			if text, known := staticString(other, scan.Checker, 0); known && text == "" {
				return parent
			}
		}
		return nil
	}
	if ast.IsSwitchStatement(parent) && tsx.Unreparse(parent.Expression()) == outer {
		for _, clause := range parent.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
			if ast.IsCaseClause(clause) && literal(clause.Expression()) {
				return clause
			}
		}
		return nil
	}
	if call := methodCall(outer, nil); call != nil {
		name := crlfLineSplitMethodName(call)
		argument := astkit.Argument(call, 0)
		if name == "endsWith" && len(tsx.Arguments(call)) == 1 && literal(argument) {
			return call
		}
		if name == "match" && endAnchoredRegex(argument, scan, 0) {
			return call
		}
		return nil
	}
	if !ast.IsCallExpression(parent) || astkit.Argument(parent, 0) != outer {
		return nil
	}
	callee := tsx.Unreparse(parent.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	if (name == "test" || name == "exec") && endAnchoredRegex(callee.Expression(), scan, 0) {
		return parent
	}
	return nil
}

func forOfLineReferences(outer *ast.Node, scan *boundary.Scan) []*ast.Node {
	loop := tsx.Parent(outer)
	if !ast.IsForOfStatement(loop) || tsx.Unreparse(loop.Expression()) != outer {
		return nil
	}
	list := loop.Initializer()
	if !ast.IsVariableDeclarationList(list) {
		return nil
	}
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 || !ast.IsIdentifier(declarations[0].Name()) {
		return nil
	}
	declaration := declarations[0]
	found := boundary.References(declaration.Name(), declaration, loop, scan)
	if slices.ContainsFunc(found, isWritten) {
		return nil
	}
	return found
}

// The empty key stands for undefined: it cannot match the fixed index pattern.
func fixedIndex(node *ast.Node, scan *boundary.Scan) string {
	value := sharedmisc.UnwrapExpression(node)
	if value == nil {
		return ""
	}
	var key string
	if ast.IsNumericLiteral(value) {
		number, valid := jskit.ToNumber(value.Text())
		if !valid {
			return ""
		}
		key = jskit.NumberToString(number)
	} else {
		key, _ = staticString(value, scan.Checker, 0)
	}
	if fixedIndexPattern.Test(key) {
		return key
	}
	return ""
}

// Only direct sibling statements establish execution order for a guaranteed replacement.
func isEarlierStatement(before, after *ast.Node) bool {
	first := tsx.FindAncestor(before, ast.IsStatement)
	second := tsx.FindAncestor(after, ast.IsStatement)
	return first != nil && second != nil && tsx.Parent(first) == tsx.Parent(second) && first.End() <= tsx.Start(ast.GetSourceFileOfNode(second), second)
}

func replacementPrecedesUse(replacement, use *ast.Node) bool {
	first := tsx.FindAncestor(replacement, ast.IsStatement)
	for capture := tsx.FindAncestor(use, ast.IsStatement); first != nil && capture != nil; capture = enclosingCaptureStatement(capture) {
		if tsx.Parent(first) == tsx.Parent(capture) && !ast.IsIfStatement(tsx.Parent(capture)) {
			return first.End() <= tsx.Start(ast.GetSourceFileOfNode(capture), capture)
		}
	}
	return false
}

func enclosingCaptureStatement(capture *ast.Node) *ast.Node {
	parent := tsx.Parent(capture)
	// An earlier sibling of an if runs before either branch. Keep the replacement in its own scope.
	if ast.IsIfStatement(parent) {
		return parent
	}
	if !ast.IsBlock(parent) {
		return nil
	}
	container := tsx.Parent(parent)
	if ast.IsIfStatement(container) || ast.IsTryStatement(container) {
		return container
	}
	if ast.IsCatchClause(container) && ast.IsTryStatement(tsx.Parent(container)) {
		return tsx.Parent(container)
	}
	if ast.IsBlock(container) || ast.IsSourceFile(container) {
		return parent
	}
	return nil
}

type lineUse struct {
	line  *ast.Node
	index string
	use   *ast.Node
}

type lineSources struct {
	eachLine       []lineUse
	indexed        []lineUse
	searches       []*ast.Node
	derived        []*ast.Node
	writtenIndexes *jskit.Map[string, []*ast.Node]
	fills          []*ast.Node
	limit          *int
}

func collectDestructuredLines(declaration *ast.Node, scan *boundary.Scan, sources *lineSources) {
	if !ast.IsArrayBindingPattern(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) {
		return
	}
	for index, element := range declaration.Name().Elements() {
		if sources.limit != nil && index >= *sources.limit {
			break
		}
		if !ast.IsBindingElement(element) || element.Name() == nil || !ast.IsIdentifier(element.Name()) || element.AsBindingElement().DotDotDotToken != nil || element.Initializer() != nil {
			continue
		}
		for _, line := range boundary.References(element.Name(), element, scan.SourceFile.AsNode(), scan) {
			sources.indexed = append(sources.indexed, lineUse{line, jskit.NumberToString(float64(index)), declaration})
		}
	}
}

// How one occurrence of the lines array hands out its lines.
func collectLines(array *ast.Node, scan *boundary.Scan, sources *lineSources) {
	outer := outermost(array)
	parent := tsx.Parent(outer)
	for _, line := range forOfLineReferences(outer, scan) {
		sources.eachLine = append(sources.eachLine, lineUse{line: line, use: parent})
	}
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == outer {
		collectDestructuredLines(parent, scan, sources)
	}
	if ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == outer {
		key := tsx.Unreparse(parent.AsElementAccessExpression().ArgumentExpression)
		index := fixedIndex(key, scan)
		if isWritten(parent) {
			writes, _ := sources.writtenIndexes.Get(index)
			sources.writtenIndexes.Set(index, append(writes, parent))
		} else if index != "" || scan.Checker.GetTypeAtLocation(key).Flags()&checker.TypeFlagsNumberLike != 0 {
			sources.indexed = append(sources.indexed, lineUse{parent, index, parent})
		}
	}
	call := methodCall(outer, nil)
	if call == nil {
		return
	}
	name := crlfLineSplitMethodName(call)
	switch name {
	case "at":
		sources.indexed = append(sources.indexed, lineUse{call, fixedIndex(astkit.Argument(call, 0), scan), call})
	case "fill":
		arguments := tsx.Arguments(call)
		if len(arguments) <= 1 && !slices.ContainsFunc(arguments, ast.IsSpreadElement) && ast.IsExpressionStatement(tsx.Parent(call)) {
			sources.fills = append(sources.fills, call)
		}
	case "includes", "indexOf", "lastIndexOf":
		sources.searches = append(sources.searches, call)
	case "every", "filter", "find", "findIndex", "findLast", "findLastIndex", "flatMap", "forEach", "map", "some":
		if function := localFunction(astkit.Argument(call, 0), scan); function != nil {
			for _, line := range parameterReferences(function, 0, scan) {
				sources.eachLine = append(sources.eachLine, lineUse{line: line, use: call})
			}
		}
	}
	if name == "filter" || name == "slice" {
		sources.derived = append(sources.derived, call)
	}
}

func directLineAssignment(write *ast.Node) *ast.Node {
	assignment := tsx.Parent(outermost(write))
	if ast.IsBinaryExpression(assignment) && assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken && ast.IsExpressionStatement(tsx.Parent(assignment)) {
		return assignment
	}
	return nil
}

func isDirectConstAlias(alias, binding, scope *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableDeclaration(alias) || !coresyntaxast.IsConstDeclaration(alias) {
		return false
	}
	if !ast.IsVariableDeclaration(binding) || !coresyntaxast.IsConstDeclaration(binding) {
		return false
	}
	if tsx.Parent(tsx.Parent(tsx.Parent(alias))) != scope || tsx.Parent(tsx.Parent(tsx.Parent(binding))) != scope {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(alias.Initializer())
	if initializer == nil || !ast.IsIdentifier(initializer) {
		return false
	}
	symbol := boundary.IdentifierBinding(initializer, typeChecker)
	return symbol != nil && slices.Contains(symbol.Declarations, binding)
}

func includesGuaranteedMatch(call *ast.Node, needle string, sources *lineSources, scan *boundary.Scan) bool {
	callee := tsx.Unreparse(call.Expression())
	if crlfLineSplitMethodName(call) != "includes" || len(tsx.Arguments(call)) != 1 || !coreresource.IsAccess(callee) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := boundary.IdentifierBinding(receiver, scan.Checker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	binding := symbol.Declarations[0]
	outer := outermost(call)
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != outer {
		return false
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 || !ast.IsVariableStatement(tsx.Parent(list)) {
		return false
	}
	statement := tsx.Parent(list)
	scope := tsx.Parent(statement)
	if !ast.IsSourceFile(scope) && !ast.IsBlock(scope) {
		return false
	}
	statements := tsx.Statements(scope)
	index := slices.Index(statements, statement)
	if index <= 0 {
		return false
	}
	previous := statements[index-1]
	writes, _ := sources.writtenIndexes.Get("0")
	return slices.ContainsFunc(writes, func(write *ast.Node) bool {
		target := sharedmisc.UnwrapExpression(write.Expression())
		if !ast.IsIdentifier(target) {
			return false
		}
		targetSymbol := boundary.IdentifierBinding(target, scan.Checker)
		if targetSymbol == nil || len(targetSymbol.Declarations) == 0 {
			return false
		}
		targetBinding := targetSymbol.Declarations[0]
		if targetBinding != binding && !isDirectConstAlias(targetBinding, binding, scope, scan.Checker) {
			return false
		}
		assignment := directLineAssignment(write)
		if assignment == nil || tsx.Parent(assignment) != previous {
			return false
		}
		text, _ := staticString(assignment.AsBinaryExpression().Right, scan.Checker, 0)
		return text == needle
	})
}

func allLinesOverwritten(use *ast.Node, sources *lineSources) bool {
	for _, fill := range sources.fills {
		if replacementPrecedesUse(fill, use) {
			return true
		}
	}
	limit := sources.limit
	if limit == nil || sources.writtenIndexes.Len() < *limit {
		return false
	}
	covered := 0
	sources.writtenIndexes.Each(func(index string, writes []*ast.Node) {
		if index == "" {
			return
		}
		number, _ := jskit.ToNumber(index)
		if number >= float64(*limit) {
			return
		}
		for _, write := range writes {
			if directLineAssignment(write) != nil && replacementPrecedesUse(write, use) {
				covered++
				break
			}
		}
	})
	return covered == *limit
}

func compareArrayLines(sources *lineSources, scan *boundary.Scan) *ast.Node {
	for _, call := range sources.searches {
		needle := lineLiteral(astkit.Argument(call, 0), scan)
		if needle != "" && !allLinesOverwritten(call, sources) && !includesGuaranteedMatch(call, needle, sources, scan) {
			return call
		}
	}
	for _, indexed := range sources.indexed {
		if allLinesOverwritten(indexed.use, sources) {
			continue
		}
		var writes []*ast.Node
		if indexed.index == "" {
			writes = slices.Concat(sources.writtenIndexes.Values()...)
		} else {
			writes, _ = sources.writtenIndexes.Get(indexed.index)
		}
		if slices.ContainsFunc(writes, func(write *ast.Node) bool { return !isEarlierStatement(indexed.use, write) }) {
			continue
		}
		for _, value := range sameValues(indexed.line, scan) {
			if comparison := exactComparison(value, scan, false); comparison != nil {
				return comparison
			}
		}
	}
	for _, root := range sources.eachLine {
		if allLinesOverwritten(root.use, sources) {
			continue
		}
		for _, line := range sameValues(root.line, scan) {
			if comparison := exactComparison(line, scan, true); comparison != nil {
				return comparison
			}
		}
	}
	return nil
}

// A helper can receive both file text and an object with its own string-only split method.
// An unresolved Node import is often typed as any, but the file read still proves that source.
func supportsRegexDelimiter(split *ast.Node, typeChecker *checker.Checker) bool {
	callee := tsx.Unreparse(split.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	receiverType := typeChecker.GetTypeAtLocation(receiver)
	if receiverType.Flags()&checker.TypeFlagsAny != 0 {
		value := receiver
		for depth := 0; depth <= maxFollowDepth && ast.IsIdentifier(value); depth++ {
			initializer := constInitializer(value, typeChecker)
			if initializer == nil {
				return false
			}
			value = sharedmisc.UnwrapExpression(initializer)
		}
		return ast.IsCallExpression(value) || ast.IsAwaitExpression(value)
	}
	members := []*checker.Type{receiverType}
	if receiverType.IsUnion() {
		members = receiverType.Types()
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
	}
	return true
}

func firstExactMatch(split *ast.Node, scan *boundary.Scan) *ast.Node {
	arrays := []*ast.Node{split}
	for index := 0; index < len(arrays) && index < maxDerivedArrays; index++ {
		sources := &lineSources{writtenIndexes: jskit.NewMap[string, []*ast.Node]()}
		if index == 0 {
			if count := sharedmisc.UnwrapExpression(astkit.Argument(split, 1)); count != nil && ast.IsNumericLiteral(count) {
				limit := splitLimit(count.Text())
				sources.limit = &limit
			}
		}
		for _, value := range sameValues(arrays[index], scan) {
			collectLines(value, scan, sources)
		}
		// A computed write may normalize the entire array.
		if sources.writtenIndexes.Has("") {
			continue
		}
		if comparison := compareArrayLines(sources, scan); comparison != nil {
			return comparison
		}
		for _, derived := range sources.derived {
			if !allLinesOverwritten(derived, sources) {
				arrays = append(arrays, derived)
			}
		}
	}
	return nil
}

func CheckCrlfLineSplit(context *rule.Context, file string) []*rule.Finding {
	text := context.File.Text()
	if !strings.Contains(text, "readFile") || !strings.Contains(text, "split") || coreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return nil
	}
	scan := &boundary.Scan{
		SourceFile:       context.File,
		Checker:          context.Checker,
		ReferencesByName: jskit.NewMap[string, *jskit.Map[*ast.Node, []*ast.Node]](),
	}
	splits := jskit.NewSet[*ast.Node]()
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		for _, read := range readText(node, scan) {
			for _, value := range sameValues(read, scan) {
				if split := newlineSplit(value, scan); split != nil {
					splits.Add(split)
				}
			}
		}
		return false
	}, nil)
	findings := []*rule.Finding{}
	for _, split := range splits.Values() {
		comparison := firstExactMatch(split, scan)
		if comparison == nil {
			continue
		}
		line, column := tsx.ECMALineAndCharacter(context.File, context.Start(split))
		comparedLine, _ := tsx.ECMALineAndCharacter(context.File, context.Start(comparison))
		finding := rule.EmptyFinding().
			Set("file", file).
			Set("line", line+1).
			Set("column", column+1).
			Set("ruleId", "crlf-unsafe-line-split").
			SetIf(!supportsRegexDelimiter(split, context.Checker), "fixable", false).
			Set("message", "This file text is split on '\\n' alone, so in a file with CRLF line endings terminated lines keep a trailing '\\r' which can change the result of the exact comparison on line "+jskit.NumberToString(float64(comparedLine+1))+" in this file. Split on /\\r?\\n/ or normalize the line endings first.").
			Set("contextualReason", "Only files with CRLF line endings are affected, such as a Windows checkout with Git core.autocrlf; LF-only files compare as intended.")
		findings = append(findings, finding)
	}
	jskit.SortStable(findings, func(left, right *rule.Finding) int {
		if difference := left.Line() - right.Line(); difference != 0 {
			return difference
		}
		return left.Column() - right.Column()
	})
	return findings
}
