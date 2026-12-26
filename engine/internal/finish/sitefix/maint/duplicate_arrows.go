package maint

import (
	"context"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Copies that are arrow functions, exported ones and configuration callbacks.

type exportedArrowShape struct {
	name      string
	signature string
	statement *ast.Node
}

// exportedArrow: both exported arrows stay in place, since in CommonJS a consumer can replace either export
// independently. False when the arrow is not `export const name = (typed parameters): Type => { ... };`.
func exportedArrow(site *duplicateSite) (exportedArrowShape, bool) {
	fn, source := site.fn, site.source
	variable := parent(fn)
	if !ast.IsArrowFunction(fn) || variable == nil || !ast.IsVariableDeclaration(variable) || !ast.IsIdentifier(variable.Name()) {
		return exportedArrowShape{}, false
	}
	list := parent(variable)
	if list == nil || !ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsConst == 0 ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return exportedArrowShape{}, false
	}
	statement := parent(list)
	if statement == nil || !ast.IsVariableStatement(statement) || parent(statement) != source.AsNode() || !exported(statement) ||
		variable.Type() != nil {
		return exportedArrowShape{}, false
	}
	if len(modifierNodes(fn)) > 0 || fn.TypeParameterList() != nil || tsx.DeclaredType(fn) == nil || ast.IsTypePredicateNode(fn.Type()) ||
		!simpleParameters(fn) || callSensitive(fn) {
		return exportedArrowShape{}, false
	}
	for _, parameter := range functionParameters(fn) {
		declaration := parameter.AsParameterDeclaration()
		if declaration.Type == nil || declaration.DotDotDotToken != nil || tsx.QuestionToken(parameter) != nil {
			return exportedArrowShape{}, false
		}
	}
	content := source.Text()
	arrow := fn.AsArrowFunction().EqualsGreaterThanToken
	signature := jskit.TrimEnd(slice(content, start(fn), start(arrow)))
	if !strings.HasPrefix(signature, "(") || lineBreak.MatchString(signature) {
		return exportedArrowShape{}, false
	}
	if !blank(slice(content, arrow.End(), start(fn.Body()))) {
		return exportedArrowShape{}, false
	}
	if suffix := slice(content, fn.Body().End(), statement.End()); suffix != ";" && suffix != "" {
		return exportedArrowShape{}, false
	}
	return exportedArrowShape{name: variable.Name().Text(), signature: signature, statement: statement}, true
}

// camelWords is name.split(/(?=[A-Z])/).
func camelWords(name string) []string {
	var words []string
	from := 0
	for index := 1; index < len(name); index++ {
		if name[index] >= 'A' && name[index] <= 'Z' {
			words = append(words, name[from:index])
			from = index
		}
	}
	return append(words, name[from:])
}

var camelName = jsre.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`, "")

// commonWords is the camelCase words every name starts and ends with, joined as one lower camelCase name; "" for
// none.
func commonWords(names []string) string {
	split := make([][]string, len(names))
	shortest := -1
	for index, name := range names {
		split[index] = camelWords(name)
		if shortest < 0 || len(split[index]) < shortest {
			shortest = len(split[index])
		}
	}
	sameAt := func(pick func(words []string) int) bool {
		for _, words := range split {
			if words[pick(words)] != split[0][pick(split[0])] {
				return false
			}
		}
		return true
	}
	leading := 0
	for leading < shortest && sameAt(func([]string) int { return leading }) {
		leading++
	}
	trailing := 0
	for leading+trailing < shortest && sameAt(func(words []string) int { return len(words) - 1 - trailing }) {
		trailing++
	}
	joined := strings.Join(split[0][:leading], "") + strings.Join(split[0][len(split[0])-trailing:], "")
	if !camelName.Test(joined) {
		return ""
	}
	return jskit.ToLowerCase(joined[:1]) + joined[1:]
}

func (r *run) shareExportedArrows(sites []*duplicateSite) *sitefix.Result {
	if len(sites) != 2 || sites[0].file != sites[1].file || r.testPath(sites[0].fileName(), sites[0].file) {
		return nil
	}
	first, second := sites[0], sites[1]
	original, originalOK := exportedArrow(first)
	copy, copyOK := exportedArrow(second)
	if !originalOK || !copyOK || original.signature != copy.signature || text(first.fn.Body()) != text(second.fn.Body()) {
		return nil
	}
	typeChecker := r.checkerFor(sites)
	resolved := [][]string{r.bindings(typeChecker, first), r.bindings(typeChecker, second)}
	if len(resolved[0]) != len(resolved[1]) {
		return nil
	}
	for index, binding := range resolved[0] {
		if binding == "" || binding != resolved[1][index] {
			return nil
		}
	}
	// Named for what both exports share, such as getTokenOptions for getAccessTokenOptions and
	// getRefreshTokenOptions.
	sharedName := commonWords([]string{original.name, copy.name})
	helper := original.name + "Implementation"
	if sharedName != "" && len(camelWords(sharedName)) > 1 && !nameUsed(first.source.AsNode(), sharedName) {
		helper = sharedName
	}
	if nameUsed(first.source.AsNode(), helper) || nameUsed(first.source.AsNode(), "eval") {
		return nil
	}
	for _, name := range []string{original.name, copy.name, "caller", "callee", "stack", "captureStackTrace"} {
		if nameUsed(first.fn.Body(), name) {
			return nil
		}
	}
	var arguments []string
	for _, parameter := range functionParameters(first.fn) {
		name, _ := parameterName(parameter)
		arguments = append(arguments, name)
	}
	call := helper + "(" + strings.Join(arguments, ", ") + ")"
	newline := newlineOf(first.source.Text())
	arrow := first.fn.AsArrowFunction().EqualsGreaterThanToken
	edits := []sitefix.Edit{
		{Start: arrow.End(), End: start(first.fn.Body()), NewText: " " + call + ";" + newline + newline + "function " + helper + original.signature + " "},
		{Start: start(second.fn.Body()), End: second.fn.Body().End(), NewText: call},
	}
	if original.statement.End() != first.fn.Body().End() {
		edits = append(edits, sitefix.Edit{Start: first.fn.Body().End(), End: original.statement.End()})
	}
	return &sitefix.Result{
		Edits:          edits,
		RequiresReview: true,
		Note:           "Both exported functions keep their signatures and call a private implementation. Confirm that they should evolve together.",
	}
}

var trailingJS = jsre.MustCompile(`\.js$`, "")

// configChecker resolves the direct, relative type imports the configuration's type names, so an unknown callback
// input is told apart from an unresolved any. As in the JavaScript, nothing the imported files import is resolved.
func (r *run) configChecker(first *duplicateSite, variable *ast.Node) *checker.Checker {
	source := first.source
	var imported []*ast.SourceFile
	for _, statement := range moduleImports(source) {
		clause := statement.AsImportDeclaration().ImportClause
		if clause == nil {
			continue
		}
		named := clause.AsImportClause().NamedBindings
		if named == nil || !ast.IsNamedImports(named) {
			continue
		}
		used := false
		for _, binding := range named.AsNamedImports().Elements.Nodes {
			if nameUsed(variable.Type(), binding.Name().Text()) {
				used = true
				break
			}
		}
		if !used {
			continue
		}
		specifier, _ := moduleSpecifierText(statement)
		if !strings.HasPrefix(specifier, ".") {
			continue
		}
		target := nodepath.Posix.Join(nodepath.Posix.Dirname(first.file), trailingJS.Replace(specifier, func(*jsre.Match) string { return "" }))
		if strings.HasPrefix(target, "../") {
			continue
		}
		if entry := r.load.Load(target + ".ts"); entry != nil && entry.Source != nil && entry.Source != source {
			imported = append(imported, withoutImports(entry.Source))
		}
	}
	options := &core.CompilerOptions{
		Strict:           core.TSTrue,
		Lib:              []string{"lib.es5.d.ts"},
		Types:            []string{},
		Module:           core.ModuleKindESNext,
		ModuleResolution: core.ModuleResolutionKindBundler,
		NoEmit:           core.TSTrue,
		Checkers:         new(1),
	}
	program := newSharedProgram(append([]*ast.SourceFile{source}, imported...), copiedText, options)
	typeChecker, _ := program.GetTypeChecker(context.Background())
	return typeChecker
}

// withoutImports is the file with every module specifier replaced by one that resolves to nothing.
func withoutImports(source *ast.SourceFile) *ast.SourceFile {
	if len(source.Imports()) == 0 {
		return source
	}
	text := []byte(source.Text())
	for _, specifier := range source.Imports() {
		for index := scanner.SkipTrivia(source.Text(), specifier.Pos()) + 1; index < specifier.End()-1; index++ {
			text[index] = '?'
		}
	}
	return parser.ParseSourceFile(source.ParseOptions(), string(text), source.ScriptKind)
}

// configDeclaration is the declaration around a callback property: `const x: T = { items: [{ prop: (v) => ... }] }`
// at the top level.
type configDeclaration struct {
	property, array, variable, statement *ast.Node
}

func configDeclarationOf(fn *ast.Node, source *ast.SourceFile) (configDeclaration, bool) {
	property := parent(fn)
	if property == nil || !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) {
		return configDeclaration{}, false
	}
	array := ancestor(property, 2)
	if array == nil || !ast.IsArrayLiteralExpression(array) || parent(array) == nil || !ast.IsPropertyAssignment(parent(array)) {
		return configDeclaration{}, false
	}
	variable := ancestor(array, 3)
	if variable == nil || !ast.IsVariableDeclaration(variable) || tsx.DeclaredType(variable) == nil || !ast.IsIdentifier(variable.Name()) {
		return configDeclaration{}, false
	}
	statement := ancestor(variable, 2)
	list := parent(variable)
	initializer := variable.Initializer()
	if statement == nil || !ast.IsVariableStatement(statement) || parent(statement) != source.AsNode() ||
		!ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsConst == 0 ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 || initializer == nil ||
		!ast.IsObjectLiteralExpression(initializer) || initializer != ancestor(array, 2) {
		return configDeclaration{}, false
	}
	return configDeclaration{property: property, array: array, variable: variable, statement: statement}, true
}

// ancestor is node.parent repeated; nil past the root.
func ancestor(node *ast.Node, levels int) *ast.Node {
	for ; levels > 0 && node != nil; levels-- {
		node = parent(node)
	}
	return node
}

func sitesAreCopies(sites []*duplicateSite, fn *ast.Node, property *ast.Node, array *ast.Node) bool {
	for _, site := range sites {
		copy := site.fn
		owner := parent(copy)
		if !ast.IsArrowFunction(copy) || owner == nil || !ast.IsPropertyAssignment(owner) ||
			text(owner.Name()) != property.Name().Text() || ancestor(owner, 2) != array || text(copy) != text(fn) {
			return false
		}
	}
	return true
}

// plainParameterOf is the callback's single plain parameter; nil when the callback has any other signature or reads
// the call stack.
func plainParameterOf(fn *ast.Node) *ast.Node {
	parameters := functionParameters(fn)
	if len(modifierNodes(fn)) > 0 || len(parameters) != 1 || fn.TypeParameterList() != nil || fn.Type() != nil || callSensitive(fn) {
		return nil
	}
	parameter := parameters[0]
	declaration := parameter.AsParameterDeclaration()
	if !ast.IsIdentifier(parameter.Name()) || declaration.Type != nil || declaration.Initializer != nil ||
		tsx.QuestionToken(parameter) != nil || declaration.DotDotDotToken != nil {
		return nil
	}
	for _, word := range []string{"eval", "stack", "caller", "callee", "captureStackTrace"} {
		if nameUsed(fn.Body(), word) {
			return nil
		}
	}
	return parameter
}

func callbacksTakeAndReturnUnknown(sites []*duplicateSite, typeChecker *checker.Checker) bool {
	for _, site := range sites {
		copy := site.fn
		contextual := typeChecker.GetContextualType(copy, checker.ContextFlagsNone)
		var signatures []*checker.Signature
		if contextual != nil {
			signatures = typeChecker.GetSignaturesOfType(typeChecker.GetNonNullableType(contextual), checker.SignatureKindCall)
		}
		if typeChecker.GetTypeAtLocation(functionParameters(copy)[0]).Flags() != checker.TypeFlagsUnknown || contextual == nil ||
			len(signatures) != 1 || typeChecker.GetReturnTypeOfSignature(signatures[0]).Flags() != checker.TypeFlagsUnknown {
			return false
		}
	}
	return true
}

// helperSlotOf: each duplicated property gets its own anchor line, so adjacent duplicated properties can be applied
// together. False when this property is not among the first two or shares a key prefix with another duplicated one.
func helperSlotOf(array *ast.Node, property *ast.Node) (int, bool) {
	var order []string
	counts := map[string]int{}
	for _, element := range array.AsArrayLiteralExpression().Elements.Nodes {
		if !ast.IsObjectLiteralExpression(element) {
			continue
		}
		for _, member := range element.AsObjectLiteralExpression().Properties.Nodes {
			if !ast.IsPropertyAssignment(member) || !ast.IsArrowFunction(member.Initializer()) {
				continue
			}
			key := text(member)
			if _, seen := counts[key]; !seen {
				order = append(order, key)
			}
			counts[key]++
		}
	}
	own := text(property)
	slot := -1
	var keys []string
	for _, key := range order {
		if counts[key] > 1 {
			keys = append(keys, key)
		}
	}
	for index, key := range keys {
		if key == own {
			slot = index
			break
		}
	}
	if slot < 0 || slot > 1 {
		return 0, false
	}
	for _, key := range keys {
		if key != own && strings.HasPrefix(key, property.Name().Text()+":") {
			return 0, false
		}
	}
	return slot, true
}

// lineAboveBlankLine is the end of the line above the blank line that precedes top; false when there is none.
func lineAboveBlankLine(content string, top int) (int, bool) {
	blankRow := 0
	if top > 0 {
		blankRow = lineStart(content, top-1)
	}
	if blankRow <= 0 || !blank(slice(content, blankRow, top)) {
		return 0, false
	}
	if blankRow >= 2 && content[blankRow-2] == '\r' {
		return blankRow - 2, true
	}
	return blankRow - 1, true
}

type helperAnchors struct {
	top, above, after int
	hasAbove          bool
	aboveUsable       bool
}

// helperAnchorsOf is where the helper text goes around the declaration; false when the declaration is not alone on
// its lines.
func helperAnchorsOf(content string, statement *ast.Node, slot int) (helperAnchors, bool) {
	declarationStart := start(statement)
	if comment, ok := firstLeadingComment(content, statement.Pos()); ok {
		declarationStart = comment.Pos()
	}
	top := lineStart(content, declarationStart)
	if !blank(slice(content, top, declarationStart)) {
		return helperAnchors{}, false
	}
	// Both helpers sit together above the declaration: the first after the line above the blank line that precedes
	// it, the second just before it. Without such a blank line the second helper follows the declaration instead.
	above, hasAbove := lineAboveBlankLine(content, top)
	aboveUsable := hasAbove && !blank(slice(content, lineStart(content, above), above))
	after := nextLineStart(content, statement.End())
	if !aboveUsable && slot != 0 && !blank(slice(content, statement.End(), after)) {
		return helperAnchors{}, false
	}
	return helperAnchors{top: top, above: above, hasAbove: hasAbove, aboveUsable: aboveUsable, after: after}, true
}

func helperInsertion(anchors helperAnchors, slot int, helperText string, newline string) sitefix.Edit {
	if anchors.aboveUsable && anchors.hasAbove {
		if slot != 0 {
			return sitefix.Edit{Start: anchors.top, End: anchors.top, NewText: helperText + newline + newline}
		}
		return sitefix.Edit{Start: anchors.above, End: anchors.above, NewText: newline + newline + helperText}
	}
	if slot != 0 {
		return sitefix.Edit{Start: anchors.after, End: anchors.after, NewText: newline + helperText + newline}
	}
	return sitefix.Edit{Start: anchors.top, End: anchors.top, NewText: helperText + newline + newline}
}

var (
	lineContinuation = jsre.MustCompile(`\\\r?\n`, "")
	lineSplit        = jsre.MustCompile(`\r?\n`, "")
)

func (r *run) shareConfigCallbacks(sites []*duplicateSite) *sitefix.Result {
	first := sites[0]
	fn, source := first.fn, first.source
	if len(sites) < 2 || !ast.IsExternalModule(source) {
		return nil
	}
	for _, site := range sites {
		if site.file != first.file {
			return nil
		}
	}
	declaration, ok := configDeclarationOf(fn, source)
	if !ok || !sitesAreCopies(sites, fn, declaration.property, declaration.array) {
		return nil
	}
	parameter := plainParameterOf(fn)
	if parameter == nil {
		return nil
	}
	// A small offline checker needs only the two interface declarations, not the application's dependency graph.
	if !callbacksTakeAndReturnUnknown(sites, r.configChecker(first, declaration.variable)) {
		return nil
	}
	helper, ok := configCallbackName(sites, declaration.property, declaration.variable, source)
	if !ok {
		return nil
	}
	slot, ok := helperSlotOf(declaration.array, declaration.property)
	if !ok {
		return nil
	}
	content := source.Text()
	anchors, ok := helperAnchorsOf(content, declaration.statement, slot)
	if !ok {
		return nil
	}
	original := text(fn.Body())
	// Reindent only simple single-line strings; whitespace inside a template literal can be observable.
	if strings.Contains(original, "`") || lineContinuation.Test(original) {
		return nil
	}
	newline := newlineOf(content)
	indentation := indentationAt(content, start(declaration.property))
	lines := lineSplit.Split(original)
	for index, line := range lines {
		if index > 0 && strings.HasPrefix(line, indentation) {
			lines[index] = line[len(indentation):]
		}
	}
	helperText := "function " + helper + "(" + parameter.Name().Text() + ": unknown) " + strings.Join(lines, newline)
	// The helper takes the callback's one parameter and reads no `this` or `arguments`, so the field can hold it.
	var edits []sitefix.Edit
	for _, site := range sites {
		edits = append(edits, sitefix.Edit{Start: start(site.fn), End: site.fn.End(), NewText: helper})
	}
	edits = append(edits, helperInsertion(anchors, slot, helperText, newline))
	return &sitefix.Result{
		Edits:          edits,
		RequiresReview: true,
		Note:           "Moves the matching callback bodies into a named helper that each field uses. Check that these fields should evolve together.",
	}
}

// siblingKey is the string `key` of the object literal that holds the site's function as a property, or "".
func siblingKey(site *duplicateSite) string {
	assignment := parent(site.fn)
	if assignment == nil || !ast.IsPropertyAssignment(assignment) ||
		parent(assignment) == nil || !ast.IsObjectLiteralExpression(parent(assignment)) {
		return ""
	}
	for _, member := range parent(assignment).AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(member) || text(member.Name()) != "key" {
			continue
		}
		if initializer := member.Initializer(); ast.IsStringLiteral(initializer) {
			return initializer.Text()
		}
		return ""
	}
	return ""
}

// configCallbackName is named after the property and what the fields' keys share, such as transformDiscountDate for
// discountStartDate and discountEndDate; otherwise after the configuration variable and the property.
func configCallbackName(sites []*duplicateSite, property *ast.Node, variable *ast.Node, source *ast.SourceFile) (string, bool) {
	keys := make([]string, 0, len(sites))
	allKeyed := true
	for _, site := range sites {
		key := siblingKey(site)
		if key == "" {
			allKeyed = false
		}
		keys = append(keys, key)
	}
	shared := ""
	if allKeyed {
		shared = commonWords(keys)
	}
	if shared != "" {
		if described := property.Name().Text() + capitalized(shared); !nameUsed(source.AsNode(), described) {
			return described, true
		}
	}
	fallback := variable.Name().Text() + capitalized(property.Name().Text())
	if !nameUsed(source.AsNode(), fallback) {
		return fallback, true
	}
	return "", false
}
