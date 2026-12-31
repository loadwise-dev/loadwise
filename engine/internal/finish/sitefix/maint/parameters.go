package maint

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A long parameter list of a local helper becomes one destructured object, named at every direct call.

// defaultPrintWidth is used when the project configures no width; Prettier's own 80 is rarely what a NestJS service
// is written to.
const defaultPrintWidth = 120

var printWidthSources = []struct {
	file    string
	pattern *regexp.Regexp
}{
	{".prettierrc", regexp.MustCompile(`["']?printWidth["']?\s*[:=]\s*(\d+)`)},
	{".prettierrc.json", regexp.MustCompile(`["']?printWidth["']?\s*[:=]\s*(\d+)`)},
	{".prettierrc.yaml", regexp.MustCompile(`printWidth\s*:\s*(\d+)`)},
	{".prettierrc.yml", regexp.MustCompile(`printWidth\s*:\s*(\d+)`)},
	{".editorconfig", regexp.MustCompile(`max_line_length\s*=\s*(\d+)`)},
}

// parameterState is what one run reads once for this rule.
type parameterState struct {
	widthOnce  sync.Once
	printWidth int
	mutex      sync.Mutex
	private    bool
	files      []applicationFile
	listed     bool
	search     identifierSearch
	// searched is closed when startMethodSearch is done; nil when it was not started.
	searched chan struct{}
}

type applicationFile struct{ file, absolute string }

// printWidthOf: Prettier is not guaranteed to run after a fix, so the width its configuration asks for has to be met.
func (r *run) printWidthOf() int {
	state := &r.project.parameters
	state.widthOnce.Do(func() {
		state.printWidth = defaultPrintWidth
		if r.options.Project == nil {
			return
		}
		for _, source := range printWidthSources {
			text, ok := r.options.Project.ReadFile(source.file)
			if !ok {
				continue
			}
			if match := source.pattern.FindStringSubmatch(text); match != nil {
				width, _ := strconv.ParseFloat(match[1], 64)
				state.printWidth = int(width)
				return
			}
		}
	})
	return state.printWidth
}

// columnOf is the UTF-16 column of offset.
func columnOf(text string, offset int) int {
	return jskit.Length(text[lastIndexOfNewline(text, offset-1)+1 : offset])
}

// lineLengthWith is the UTF-16 length of the line after start..end is replaced by replacement.
func lineLengthWith(text string, from int, to int, replacement string) int {
	begin := lastIndexOfNewline(text, from-1) + 1
	nextBreak := indexOfNewline(text, to)
	finish := len(text)
	if nextBreak != -1 {
		finish = nextBreak
	}
	line := strings.TrimSuffix(text[begin:from]+replacement+text[to:finish], "\r")
	return jskit.Length(line)
}

func parameterType(parameter *ast.Node) *ast.Node { return tsx.DeclaredType(parameter) }

func omittable(parameter *ast.Node) bool {
	return tsx.QuestionToken(parameter) != nil || parameter.Initializer() != nil
}

// suppliedPrefix groups every position any caller supplies, so no call is left with an object followed by positional
// arguments.
func suppliedPrefix(fn *ast.Node, calls []*ast.Node) []*ast.Node {
	supplied := 0
	for _, call := range calls {
		supplied = max(supplied, len(tsx.Arguments(call)))
	}
	parameters := tsx.Parameters(fn)
	prefix := parameters[:min(supplied, len(parameters))]
	for _, parameter := range prefix {
		if parameterType(parameter) == nil && parameter.Initializer() == nil {
			return nil
		}
		if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
			return nil
		}
		if parameter.Name().Text() == "__proto__" || len(modifierNodes(parameter)) > 0 {
			return nil
		}
	}
	// Moving a type that refers to a sibling parameter into that parameter's binding pattern can make it circular.
	for _, parameter := range prefix {
		typeNode := parameterType(parameter)
		if typeNode == nil {
			continue
		}
		for _, sibling := range prefix {
			if nameUsed(typeNode, sibling.Name().Text()) {
				return nil
			}
		}
	}
	return prefix
}

func isUndefinedLiteral(argument *ast.Node) bool {
	return ast.IsIdentifier(argument) && argument.Text() == "undefined"
}

// distinctlyTyped: swapping two arguments of a closure whose parameter types are mutually unassignable already fails
// to compile.
func distinctlyTyped(fn *ast.Node, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(fn)
	types := make([]*checker.Type, len(parameters))
	for index, parameter := range parameters {
		types[index] = typeChecker.GetTypeAtLocation(parameter)
	}
	for index, current := range types {
		for otherIndex, other := range types {
			if index != otherIndex && (typeChecker.IsTypeAssignableTo(current, other) || typeChecker.IsTypeAssignableTo(other, current)) {
				return false
			}
		}
	}
	return true
}

func directCalls(block *ast.Node, name *ast.Node) []*ast.Node {
	var calls []*ast.Node
	escapes := false
	maintanalysis.WalkNodes(block, func(node *ast.Node) {
		if node.Kind == ast.KindWithStatement || (ast.IsIdentifier(node) && node.Text() == "eval") {
			escapes = true
		}
		if !ast.IsIdentifier(node) || node.Text() != name.Text() || node == name {
			return
		}
		if ast.IsCallExpression(node.Parent) && node.Parent.Expression() == node {
			calls = append(calls, node.Parent)
		} else {
			escapes = true
		}
	})
	if escapes {
		return nil
	}
	return calls
}

// gainsPropertyName: in a named property, an anonymous function or class is assigned an observable name.
func gainsPropertyName(argument *ast.Node) bool {
	value := skipOuter(argument)
	return ast.IsArrowFunction(value) ||
		((ast.IsFunctionExpression(value) || ast.IsClassExpression(value)) && value.Name() == nil)
}

func multilineObject(properties []string, newline string, indentation string) string {
	inner := indentation + "  "
	return "{" + newline + inner + strings.Join(properties, ","+newline+inner) + "," + newline + indentation + "}"
}

type replacedRange struct {
	start, end int
	whole      bool
}

func argumentList(call *ast.Node) *ast.NodeList { return call.AsCallExpression().Arguments }

// replacedRangeOf: a call whose arguments are all grouped is rewritten up to its closing parenthesis, so the edit
// covers every row the old call used.
func replacedRangeOf(call *ast.Node, first int, last int) replacedRange {
	text := sourceOf(call).Text()
	open := argumentList(call).Pos()
	closing := call.End() - 1
	arguments := tsx.Arguments(call)
	wholeList := len(arguments) > 0 && first == start(arguments[0]) && last == arguments[len(arguments)-1].End()
	if !wholeList || !strings.Contains(slice(text, open, closing), "\n") {
		return replacedRange{start: first, end: last}
	}
	return replacedRange{start: open, end: closing, whole: true}
}

func hasCommentMarker(text string) bool {
	return strings.Contains(text, "//") || strings.Contains(text, "/*")
}

func optionsArgument(call *ast.Node, parameters []*ast.Node, firstIndex int, javaScript bool, printWidth int) (sitefix.Edit, bool) {
	text := sourceOf(call).Text()
	arguments := tsx.Arguments(call)
	endIndex := firstIndex + len(parameters)
	for _, argument := range arguments[:min(endIndex, len(arguments))] {
		if argument.Kind == ast.KindSpreadElement {
			return sitefix.Edit{}, false
		}
	}
	grouped := arguments[min(firstIndex, len(arguments)):min(endIndex, len(arguments))]
	// A TypeScript call may stop early only before optional or defaulted parameters, which the compiler enforces.
	if len(grouped) != len(parameters) && (javaScript || len(grouped) == 0) {
		return sitefix.Edit{}, false
	}
	var properties []string
	for index, argument := range grouped {
		if gainsPropertyName(argument) {
			return sitefix.Edit{}, false
		}
		if !javaScript && omittable(parameters[index]) && isUndefinedLiteral(argument) {
			continue
		}
		name := parameters[index].Name().Text()
		if ast.IsIdentifier(argument) && argument.Text() == name {
			properties = append(properties, name)
		} else {
			properties = append(properties, name+": "+tsx.Text(sourceOf(call), argument))
		}
	}
	span := replacedRangeOf(call, start(grouped[0]), grouped[len(grouped)-1].End())
	original := slice(text, span.start, span.end)
	if hasCommentMarker(original) {
		return sitefix.Edit{}, false
	}
	newline := newlineOf(original)
	indentationOffset := span.start
	if span.whole {
		indentationOffset = argumentList(call).Pos()
	}
	indentation := indentationAt(text, indentationOffset)
	inline := "{}"
	if len(properties) > 0 {
		inline = "{ " + strings.Join(properties, ", ") + " }"
	}
	tooWide := lineLengthWith(text, span.start, span.end, inline) > printWidth
	if len(properties) == 0 || !(strings.Contains(original, "\n") || tooWide) {
		return sitefix.Edit{Start: span.start, End: span.end, NewText: inline}, true
	}
	return sitefix.Edit{Start: span.start, End: span.end, NewText: multilineObject(properties, newline, indentation)}, true
}

func arrowCalls(fn *ast.Node) []*ast.Node {
	declaration := parent(fn)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.DeclaredType(declaration) != nil ||
		!ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	list := declaration.Parent
	if list.LoadFlags()&ast.NodeFlagsConst == 0 || list.Parent.Kind != ast.KindVariableStatement {
		return nil
	}
	block := list.Parent.Parent
	if block.Kind != ast.KindBlock {
		return nil
	}
	return directCalls(block, declaration.Name())
}

func hasStrictDirective(block *ast.Node) bool {
	if block.Kind != ast.KindBlock && block.Kind != ast.KindSourceFile {
		return false
	}
	for _, statement := range tsx.Statements(block) {
		if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindStringLiteral {
			break
		}
		if directive := text(statement.Expression()); directive == "'use strict'" || directive == `"use strict"` {
			return true
		}
	}
	return false
}

var commonOrModuleScript = regexp.MustCompile(`(?i)\.[cm]js$`)
var moduleScript = regexp.MustCompile(`(?i)\.mjs$`)

func isolatedModule(source *ast.SourceFile) bool {
	return ast.IsExternalModule(source) || commonOrModuleScript.MatchString(source.FileName())
}

func strictSource(source *ast.SourceFile) bool {
	return ast.IsExternalModule(source) || moduleScript.MatchString(source.FileName()) || hasStrictDirective(source.AsNode())
}

func declarationCalls(fn *ast.Node, source *ast.SourceFile) []*ast.Node {
	if fn.Name() == nil {
		return nil
	}
	for _, modifier := range modifierNodes(fn) {
		if modifier.Kind != ast.KindAsyncKeyword {
			return nil
		}
	}
	scope := fn.Parent
	if scope == source.AsNode() {
		if !isolatedModule(source) {
			return nil
		}
	} else if scope.Kind != ast.KindBlock || !functionWithBody(scope.Parent) || scope.Parent.Body() != scope {
		return nil
	}
	return directCalls(scope, fn.Name())
}

// suppliedJsParameters leaves defaults and binding patterns in place, grouping only positions that every caller
// supplies: the longest run of plain parameters, the first of equal runs.
func suppliedJsParameters(fn *ast.Node, calls []*ast.Node) []*ast.Node {
	parameters := tsx.Parameters(fn)
	supplied := len(parameters)
	for _, call := range calls {
		supplied = min(supplied, len(tsx.Arguments(call)))
	}
	bestStart, bestLength, runStart := 0, 0, 0
	for index, parameter := range parameters[:supplied] {
		spread := false
		gains := false
		for _, call := range calls {
			argument := tsx.Arguments(call)[index]
			spread = spread || argument.Kind == ast.KindSpreadElement
			gains = gains || gainsPropertyName(argument)
		}
		if spread {
			break
		}
		if parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil ||
			!ast.IsIdentifier(parameter.Name()) || parameter.Name().Text() == "__proto__" || gains {
			runStart = index + 1
			continue
		}
		if index+1-runStart > bestLength {
			bestStart, bestLength = runStart, index+1-runStart
		}
	}
	return parameters[bestStart : bestStart+bestLength]
}

// searchedMethod is a private method whose name longParameterList looks for in the other files.
type searchedMethod struct{ absolute, name string }

// startMethodSearch looks for the private methods of the long-parameter-list findings in the project's files, beside the
// caller: usedOutsideFile waits for it. Knowing every name first lets one pass over the files answer them all.
func (r *run) startMethodSearch(findings []*jsv.Object) {
	if r.options.Project == nil || r.options.IdentifierWitnesses != nil {
		return
	}
	var flagged []*jsv.Object
	for _, finding := range findings {
		if finding.Str("ruleId") == "long-parameter-list" {
			// A copy, because the caller goes on adding to the finding.
			flagged = append(flagged, finding.Clone())
		}
	}
	if len(flagged) == 0 {
		return
	}
	searched := make(chan struct{})
	r.project.parameters.searched = searched
	go func() {
		defer close(searched)
		// The builders ask again, and report a failure themselves.
		defer func() { _ = recover() }()
		methods := make([]*searchedMethod, len(flagged))
		parallelEach(len(flagged), func(index int) { methods[index] = r.searchedMethodOf(flagged[index]) })
		methods = slices.DeleteFunc(methods, func(method *searchedMethod) bool { return method == nil })
		if len(methods) == 0 {
			return
		}
		names := make([]string, len(methods))
		for index, method := range methods {
			names[index] = method.name
		}
		r.project.parameters.search.filter = newMethodFilter(names)
		for _, method := range methods {
			r.searchOutsideFile(method.absolute, method.name)
		}
	}()
}

func (r *run) searchedMethodOf(finding *jsv.Object) *searchedMethod {
	input, ok := r.builderInputFor(finding, finding.Str("file"))
	if !ok {
		return nil
	}
	fn := flaggedFunction(input.Node)
	if fn == nil || !ast.IsMethodDeclaration(fn) || !ast.IsIdentifier(fn.Name()) || !callableOnlyByName(fn) ||
		!groupable(fn, javaScriptSource.MatchString(input.File.Absolute)) {
		return nil
	}
	return &searchedMethod{absolute: input.File.Absolute, name: fn.Name().Text()}
}

// callableOnlyByName: a private method, or one with a private name, whose calls all name it and pass plain arguments.
func callableOnlyByName(fn *ast.Node) bool {
	hasPrivate := false
	for _, modifier := range modifierNodes(fn) {
		switch modifier.Kind {
		case ast.KindPrivateKeyword:
			hasPrivate = true
		case ast.KindAsyncKeyword:
		default:
			return false
		}
	}
	name := fn.Name()
	if !ast.IsPrivateIdentifier(name) && !(ast.IsIdentifier(name) && hasPrivate) {
		return false
	}
	for _, parameter := range tsx.Parameters(fn) {
		if len(modifierNodes(parameter)) > 0 {
			return false
		}
	}
	return fn.AsMethodDeclaration().AsteriskToken == nil && !nameUsed(fn, "arguments")
}

// usedOutsideFile: whether another source file of the project may name the method. failed is a read the JavaScript
// would throw on.
func (r *run) usedOutsideFile(absolute string, name string) (used bool, failed bool) {
	if searched := r.project.parameters.searched; searched != nil {
		<-searched
	}
	return r.searchOutsideFile(absolute, name)
}

func (r *run) searchOutsideFile(absolute string, name string) (used bool, failed bool) {
	project := r.options.Project
	if project == nil {
		return true, false
	}
	state := &r.project.parameters
	state.mutex.Lock()
	if !state.private {
		if !isPrivateManifest(project) {
			state.mutex.Unlock()
			return true, false
		}
		state.private = true
	}
	state.mutex.Unlock()
	paths := r.paths()
	root := project.Root()
	currentFile := paths.Resolve(root, absolute)
	if r.options.ProjectFiles != nil && canUseIndex(name) {
		if witnesses, ok := r.options.IdentifierWitnesses[name]; ok {
			elsewhere := slices.ContainsFunc(witnesses, func(file string) bool {
				return paths.Resolve(root, root, file) != currentFile
			})
			return elsewhere, false
		}
	}
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if !state.listed {
		files, ok := r.applicationFiles()
		if !ok {
			return true, false
		}
		state.files, state.listed = files, true
	}
	// name is an identifier's text, which the search needs; anything else cannot be proven absent.
	if !canUseIndex(name) {
		return true, false
	}
	return state.search.find(state.files, currentFile, name, func(entry applicationFile) (string, bool) {
		if indexed, ok := r.options.IdentifierIndex[entry.file]; ok {
			return indexed, true
		}
		return project.ReadFile(entry.file)
	})
}

var applicationSource = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)

// applicationFiles is every source file of the private package; false when the listing skipped a file.
func (r *run) applicationFiles() ([]applicationFile, bool) {
	listed := r.options.ProjectFiles
	if listed == nil {
		files, ok := r.options.Project.ListFiles()
		if !ok {
			return nil, false
		}
		listed = files
	}
	root := r.options.Project.Root()
	paths := r.paths()
	resolved := make([]string, len(listed))
	parallelEach(len(listed), func(index int) {
		if applicationSource.MatchString(listed[index]) {
			resolved[index] = paths.Resolve(root, root, listed[index])
		}
	})
	files := make([]applicationFile, 0, len(listed))
	for index, absolute := range resolved {
		if absolute != "" {
			files = append(files, applicationFile{file: listed[index], absolute: absolute})
		}
	}
	return files, true
}

// isPrivateManifest reports whether the project's package.json is private: an unreadable or malformed manifest counts
// as public.
func isPrivateManifest(project Project) bool {
	text, ok := project.ReadFile("package.json")
	if !ok {
		return false
	}
	parsed, err := jskit.JSONParse(strings.TrimPrefix(text, "\uFEFF"))
	if err != nil {
		return false
	}
	manifest, ok := parsed.(*jskit.Map[string, any])
	if !ok {
		return false
	}
	private, _ := manifest.Get("private")
	return private == true
}

// canUseIndex: an index is only exact for plain names.
func canUseIndex(name string) bool {
	if name == "" {
		return false
	}
	for _, character := range name {
		if !(character >= 0x80 || character == '$' || character == '_' || (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9')) {
			return false
		}
	}
	return true
}

// literalText is `'text' in node ? node.text : undefined`.
func literalText(node *ast.Node) (string, bool) {
	switch node.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindBigIntLiteral, ast.KindRegularExpressionLiteral, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail:
		return node.Text(), true
	case ast.KindJsxText:
		// Node.Text panics for JSX text.
		return node.AsJsxText().Text, true
	}
	return "", false
}

func (r *run) methodCalls(fn *ast.Node, source *ast.SourceFile, absolute string) ([]*ast.Node, bool) {
	name := fn.Name()
	runtimePrivate := ast.IsPrivateIdentifier(name)
	if !callableOnlyByName(fn) {
		return nil, true
	}
	nameText := name.Text()
	if !runtimePrivate {
		used, failed := r.usedOutsideFile(absolute, nameText)
		if failed {
			return nil, false
		}
		if used {
			return nil, true
		}
	}
	typeChecker := r.originalChecker(source)
	if typeChecker == nil {
		return nil, false
	}
	method := typeChecker.GetSymbolAtLocation(name)
	if method == nil || len(method.Declarations) != 1 {
		return nil, true
	}
	var calls []*ast.Node
	indirect := false
	root := source.AsNode()
	if runtimePrivate {
		root = fn.Parent
	}
	maintanalysis.WalkNodes(root, func(node *ast.Node) {
		if node.Kind == ast.KindWithStatement || (ast.IsIdentifier(node) && node.Text() == "eval") {
			indirect = true
		}
		if !runtimePrivate && ast.IsElementAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword {
			indirect = true
		}
		nodeText, hasText := literalText(node)
		if node == name || !hasText || nodeText != nameText {
			return
		}
		access := node.Parent
		if ast.IsPropertyAccessExpression(access) && access.Name() == node && access.Expression().Kind == ast.KindThisKeyword &&
			ast.IsCallExpression(access.Parent) && access.Parent.Expression() == access &&
			typeChecker.GetSymbolAtLocation(node) == method {
			calls = append(calls, access.Parent)
		} else if isReturnTypeOfThisMethod(node, method, source, typeChecker) {
			// ReturnType<typeof this.method> depends only on the return type, not the parameter list.
		} else {
			indirect = true
		}
	})
	if indirect {
		return nil, true
	}
	return calls, true
}

// isReturnTypeOfThisMethod reports whether node is the method name in `ReturnType<typeof this.method>`,
// which stays valid when the method's parameters are grouped into an options object.
func isReturnTypeOfThisMethod(node *ast.Node, method *ast.Symbol, source *ast.SourceFile, typeChecker *checker.Checker) bool {
	qualified := node.Parent
	if qualified == nil || qualified.Kind != ast.KindQualifiedName || qualified.AsQualifiedName().Right != node {
		return false
	}
	left := qualified.AsQualifiedName().Left
	if left == nil || (left.Kind != ast.KindThisKeyword && !(ast.IsIdentifier(left) && left.Text() == "this")) {
		return false
	}
	query := qualified.Parent
	if query == nil || query.Kind != ast.KindTypeQuery || query.AsTypeQueryNode().ExprName != qualified ||
		query.AsTypeQueryNode().TypeArguments != nil {
		return false
	}
	ref := query.Parent
	if ref == nil || !ast.IsTypeReferenceNode(ref) {
		return false
	}
	typeRef := ref.AsTypeReferenceNode()
	if !ast.IsIdentifier(typeRef.TypeName) || typeRef.TypeName.Text() != "ReturnType" || hasLocal(source, "ReturnType") {
		return false
	}
	if typeRef.TypeArguments == nil || len(typeRef.TypeArguments.Nodes) != 1 || typeRef.TypeArguments.Nodes[0] != query {
		return false
	}
	return typeChecker.GetSymbolAtLocation(node) == method
}

// callsForHelper: false when the JavaScript would have thrown.
func (r *run) callsForHelper(fn *ast.Node, file *sitefix.File, javaScript bool) ([]*ast.Node, bool) {
	source := file.Source
	if fn.Kind == ast.KindMethodDeclaration && fn.Parent.Kind == ast.KindClassDeclaration {
		return r.methodCalls(fn, source, file.Absolute)
	}
	if javaScript && !strictSource(source) {
		return nil, true
	}
	if fn.Kind == ast.KindArrowFunction {
		return arrowCalls(fn), true
	}
	if javaScript && fn.Kind == ast.KindFunctionDeclaration && !nameUsed(fn, "arguments") {
		return declarationCalls(fn, source), true
	}
	return nil, true
}

// parameterSpan is the run of parameters grouped into one object, with the text it replaces.
type parameterSpan struct {
	grouped  []*ast.Node
	names    []string
	original string
	file     *sitefix.File
	from, to int
}

func (r *run) groupedBinding(span parameterSpan, javaScript bool, typeChecker *checker.Checker, printWidth int) (string, bool) {
	names, file, from, to := span.names, span.file, span.from, span.to
	binding := "{ " + strings.Join(names, ", ") + " }"
	if javaScript || typeChecker == nil {
		return binding, true
	}
	text := file.Source.Text()
	// Exact optional properties must spell out the undefined accepted by an optional parameter.
	exact := r.projectOptions(file).ExactOptionalPropertyTypes.IsTrue()
	context := typeContext{source: file.Source, from: from, typeChecker: typeChecker, exact: exact}
	types, ok := parameterTypes(span.grouped, strings.Contains(span.original, "\n"), context)
	if !ok {
		return "", false
	}
	binding += ": " + types
	// A one-line type literal of a long list overflows the line, so its members go one per line.
	if !strings.Contains(types, "\n") && lineLengthWith(text, from, to, binding) > printWidth {
		pattern := "{ " + strings.Join(names, ", ") + " }"
		namesText := pattern
		if columnOf(text, from)+jskit.Length(pattern+": {") > printWidth {
			namesText = multilineObject(names, newlineOf(text), indentationAt(text, from))
		}
		multiline, _ := parameterTypes(span.grouped, true, context)
		binding = namesText + ": " + multiline
	}
	return binding, true
}

func groupingFix(fn *ast.Node, edits []sitefix.Edit) *sitefix.Result {
	if fn.Kind == ast.KindMethodDeclaration && !ast.IsPrivateIdentifier(fn.Name()) {
		return &sitefix.Result{
			Edits:          edits,
			RequiresReview: true,
			Note:           "Names the arguments at the known internal calls to this TypeScript-private method. Check runtime hooks, external callers and dynamically constructed method names before applying.",
		}
	}
	return &sitefix.Result{Edits: edits, Note: "Names the grouped arguments of this local helper at every direct call site."}
}

func typeParameterNodes(fn *ast.Node) []*ast.Node {
	list := fn.TypeParameterList()
	if list == nil {
		return nil
	}
	return tsx.WithoutReparsed(list.Nodes)
}

// groupable: whether the function's own shape allows its parameters to become one destructured object.
func groupable(fn *ast.Node, javaScript bool) bool {
	if typeParameterNodes(fn) != nil {
		return false
	}
	if returnType := tsx.DeclaredType(fn); returnType != nil && returnType.Kind == ast.KindTypePredicate {
		return false
	}
	// A non-simple parameter list makes a function's own "use strict" directive illegal.
	if hasStrictDirective(fn.Body()) || (javaScript && documentedSignature(fn)) {
		return false
	}
	if javaScript {
		return true
	}
	// TypeScript's `this` parameter has no corresponding argument at a call site.
	for _, parameter := range tsx.Parameters(fn) {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Name().Text() == "this" {
			return false
		}
	}
	return true
}

var javaScriptSource = regexp.MustCompile(`(?i)\.[cm]?jsx?$`)

func (r *run) longParameterList(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	fn := flaggedFunction(input.Node)
	if fn == nil {
		return nil
	}
	file := input.File
	source := file.Source
	javaScript := javaScriptSource.MatchString(file.Absolute)
	if !groupable(fn, javaScript) {
		return nil
	}
	calls, ok := r.callsForHelper(fn, file, javaScript)
	if !ok || len(calls) == 0 {
		return nil
	}
	var typeChecker *checker.Checker
	if !javaScript {
		if typeChecker = r.originalChecker(source); typeChecker == nil {
			return nil
		}
	}
	if fn.Kind == ast.KindArrowFunction && typeChecker != nil && distinctlyTyped(fn, typeChecker) {
		return nil
	}
	var grouped []*ast.Node
	if javaScript {
		grouped = suppliedJsParameters(fn, calls)
	} else {
		grouped = suppliedPrefix(fn, calls)
	}
	if len(grouped) < 2 {
		return nil
	}
	names := make([]string, len(grouped))
	for index, parameter := range grouped {
		names[index] = parameter.Name().Text()
		if initializer := parameter.Initializer(); initializer != nil {
			names[index] += " = " + tsx.Text(source, initializer)
		}
	}
	firstIndex := 0
	for index, parameter := range tsx.Parameters(fn) {
		if parameter == grouped[0] {
			firstIndex = index
			break
		}
	}
	from := start(grouped[0])
	to := grouped[len(grouped)-1].End()
	original := slice(source.Text(), from, to)
	if hasCommentMarker(original) {
		return nil
	}
	printWidth := r.printWidthOf()
	span := parameterSpan{grouped: grouped, names: names, original: original, file: file, from: from, to: to}
	binding, ok := r.groupedBinding(span, javaScript, typeChecker, printWidth)
	if !ok {
		return nil
	}
	edits := []sitefix.Edit{{Start: from, End: to, NewText: binding}}
	for _, call := range calls {
		edit, ok := optionsArgument(call, grouped, firstIndex, javaScript, printWidth)
		if !ok {
			return nil
		}
		edits = append(edits, edit)
	}
	return groupingFix(fn, edits)
}

// optionalType: a function, constructor or conditional type needs parentheses before `| undefined`.
func optionalType(typeText string, typeNode *ast.Node, exact bool) string {
	if !exact {
		return typeText
	}
	if typeNode != nil && (typeNode.Kind == ast.KindFunctionType || typeNode.Kind == ast.KindConstructorType ||
		typeNode.Kind == ast.KindConditionalType) {
		typeText = "(" + typeText + ")"
	}
	return typeText + " | undefined"
}

func memberType(parameter *ast.Node, source *ast.SourceFile, typeChecker *checker.Checker) (string, bool) {
	if typeNode := parameterType(parameter); typeNode != nil {
		return tsx.Text(source, typeNode), true
	}
	baseType := typeChecker.GetBaseTypeOfLiteralType(typeChecker.GetTypeAtLocation(parameter))
	// An unresolved import reads as `any`; writing that out would drop the type the default gave the parameter.
	if baseType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return "", false
	}
	return typeChecker.TypeToStringEx(baseType, parameter, checker.TypeFormatFlagsNoTruncation, nil), true
}

// typeContext is what writing the types of a grouped binding's members needs.
type typeContext struct {
	source      *ast.SourceFile
	from        int
	typeChecker *checker.Checker
	exact       bool
}

func parameterTypes(parameters []*ast.Node, multiline bool, context typeContext) (string, bool) {
	source, from, typeChecker, exact := context.source, context.from, context.typeChecker, context.exact
	members := make([]string, 0, len(parameters))
	for _, parameter := range parameters {
		if !omittable(parameter) {
			members = append(members, tsx.Text(source, parameter))
			continue
		}
		typeText, ok := memberType(parameter, source, typeChecker)
		if !ok {
			return "", false
		}
		members = append(members, parameter.Name().Text()+"?: "+optionalType(typeText, parameterType(parameter), exact))
	}
	text := source.Text()
	newline := newlineOf(text)
	indentation := indentationAt(text, from)
	inner := indentation + "  "
	if multiline {
		return "{" + newline + inner + strings.Join(members, ";"+newline+inner) + ";" + newline + indentation + "}", true
	}
	return "{ " + strings.Join(members, "; ") + " }", true
}
