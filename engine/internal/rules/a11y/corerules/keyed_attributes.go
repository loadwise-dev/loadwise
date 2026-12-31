package corerules

import (
	"slices"
	"strings"
	"sync"
	"unicode"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A translator may use any attribute name, so what proves it is the loop: it visits every element with the attribute,
// looks the attribute's value up as a message and writes the message into the element it visits.

const keyedAttributeReason = "A script in this package visits every element with this attribute, looks its value up and writes the result into the element. Check that the script handles this page."

var keyedSelector = regexp.MustCompile(`^\*?\[([\w:.-]+)\](?::not\([^()]*\))?$`)
var quotedKeyedSelector = regexp.MustCompile(`['"\x60]\*?\[[\w:.-]+\]`)

// Attributes that pages and scripts use for many things: a loop over one of them proves no translator.
var everydayAttributes = []string{"alt", "class", "data-action", "data-id", "data-key", "data-lang", "data-name", "data-type",
	"data-value", "for", "href", "id", "lang", "name", "rel", "role", "src", "style", "tabindex", "target", "title", "type", "value"}

// Tests, samples and copied libraries are not what runs on the page.
var foreignFolders = []string{"__mocks__", "__tests__", "demo", "demos", "dist", "e2e", "example", "examples", "fixtures",
	"spec", "test", "tests", "third_party", "thirdparty", "vendor", "vendors"}

// A lookup by one of these names gives a picture or a number, not words.
var otherLookup = regexp.MustCompile(`(?i)icon|svg|flag|image|img|emoji|glyph|avatar|count`)

// More loops over one attribute in one file than this are not read, so a generated bundle stays cheap.
const maxSelectionsPerAttribute = 20

// The name of a function or table that turns a key into a message.
var messageTable = regexp.MustCompile(`(?i)transl|i18n|l10n|locali[sz]|message|msg|gettext|lang|labels|strings|(?:^|\.)_?t$`)

// Translators and the build steps that translate shipped pages also live outside the application folders.
var translatorFolders = []string{"js", "build", "scripts"}

var keyedAttributesKey = rule.NewKey[*sync.Map]("a11y.package-keyed-attributes")

type keyedAttributesMemo struct{}

// namedByKeyedAttribute is true when a script of the element's package writes a message looked up by one of its
// attributes into every element that carries it.
func namedByKeyedAttribute(element *template.MarkupElement, context *RuleContext) bool {
	candidates := keyedCandidates(element)
	if len(candidates) == 0 {
		return false
	}
	written := context.Document.Memo(keyedAttributesMemo{}, func() any {
		return packageKeyedAttributes(context.FileSystem, context.Document.File)
	}).(map[string]bool)
	return slices.ContainsFunc(candidates, func(name string) bool { return written[name] })
}

type pageLabelledAttributesKey struct{}

// labelledByPageScript is true when a script the page loads writes aria-label into every element that carries one of
// the element's attributes, from a message looked up by its value.
func labelledByPageScript(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
		return false
	}
	candidates := keyedCandidates(element)
	if len(candidates) == 0 {
		return false
	}
	written := document.Memo(pageLabelledAttributesKey{}, func() any {
		names := map[string]bool{}
		for _, script := range document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript) {
			addKeyedAttributesWriting(script.source, names, true)
			addImportedKeyedAttributes(context, script, names)
		}
		return names
	}).(map[string]bool)
	return slices.ContainsFunc(candidates, func(name string) bool { return written[name] })
}

func keyedCandidates(element *template.MarkupElement) []string {
	var candidates []string
	for _, attribute := range element.Attributes {
		if attribute.Value.Kind == staticValueKind && strings.TrimSpace(attribute.Value.Text) != "" &&
			!slices.Contains(everydayAttributes, attribute.Name) {
			candidates = append(candidates, attribute.Name)
		}
	}
	return candidates
}

// packageKeyedAttributes reads the package's sources once per scan where programs share what they read.
func packageKeyedAttributes(fileSystem vfs.FS, file string) map[string]bool {
	if fileSystem == nil || !isAbsolutePath(file) {
		return map[string]bool{}
	}
	directory := nearestPackage(fileSystem, file)
	if directory == "" {
		return map[string]bool{}
	}
	carrier, shares := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !shares || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		names, _ := collectKeyedAttributes(fileSystem, directory)
		return names
	}
	shared := keyedAttributesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(directory); ok {
		return known.(map[string]bool)
	}
	names, complete := collectKeyedAttributes(fileSystem, directory)
	if complete {
		shared.Store(directory, names)
	}
	return names
}

func collectKeyedAttributes(fileSystem vfs.FS, directory string) (map[string]bool, bool) {
	names := map[string]bool{}
	collect := func(source string) bool {
		addKeyedAttributes(source, names)
		return false
	}
	excluded := func(path string, entry vfs.DirEntry) bool {
		return notPageSource(fileSystem, path, entry)
	}
	remaining := maxLanguageSources
	complete := true
	for _, folder := range slices.Concat(applicationFolders, translatorFolders) {
		if root := tspath.CombinePaths(directory, folder); fileSystem.DirectoryExists(root) {
			_, completeHere := searchSourceFolderExcept(fileSystem, root, &remaining, excluded, collect)
			complete = complete && completeHere
		}
	}
	return names, complete
}

// notPageSource is true for tests, samples, copied or minified libraries and the folders of another package.
func notPageSource(fileSystem vfs.FS, path string, entry vfs.DirEntry) bool {
	name := strings.ToLower(entry.Name())
	if !entry.IsDir() {
		return strings.HasSuffix(name, ".min.js") || strings.HasSuffix(name, "-min.js")
	}
	return slices.Contains(foreignFolders, name) || fileSystem.FileExists(tspath.CombinePaths(path, "package.json"))
}

func addKeyedAttributes(source string, names map[string]bool) {
	addKeyedAttributesWriting(source, names, false)
}

// addKeyedAttributesWriting with labelOnly counts a write of aria-label alone, which names any element.
func addKeyedAttributesWriting(source string, names map[string]bool, labelOnly bool) {
	if !quotedKeyedSelector.MatchString(source) || !messageTable.MatchString(source) && !strings.Contains(source, "t(") {
		return
	}
	if root := parseTranslator(source); root != nil {
		addKeyedLoops(root, names, labelOnly, func(_ *ast.Node, _ elementLoop) bool { return true })
	}
}

// addKeyedLoops adds the attributes of the loops below root that write a message, as far as accepts takes the loop over
// that selection.
func addKeyedLoops(root *ast.Node, names map[string]bool, labelOnly bool, accepts func(selection *ast.Node, loop elementLoop) bool) {
	selections := map[string]int{}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if name := selectedAttribute(node); name != "" && !names[name] && selections[name] < maxSelectionsPerAttribute {
			selections[name]++
			for _, loop := range loopsOver(node) {
				loop.labelOnly = labelOnly
				if accepts(node, loop) && loop.writesMessageOf(name) {
					names[name] = true
				}
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
}

func parseTranslator(source string) *ast.Node {
	for _, kind := range []core.ScriptKind{core.ScriptKindTS, core.ScriptKindTSX} {
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/translator", Path: tspath.Path("/translator")}, source, kind)
		if parsed != nil && len(parsed.Diagnostics()) == 0 {
			return parsed.AsNode()
		}
	}
	return nil
}

// selectedAttribute reads `querySelectorAll('[key]')` and `$('[key]')`, giving the name as the markup model holds it.
func selectedAttribute(node *ast.Node) string {
	if !ast.IsCallExpression(node) {
		return ""
	}
	call := node.AsCallExpression()
	callee := scriptCalledName(call)
	if callee != "querySelectorAll" && callee != "$" && callee != "jQuery" || len(call.Arguments.Nodes) != 1 {
		return ""
	}
	selector := keyedSelector.FindStringSubmatch(literalText(call.Arguments.Nodes[0]))
	if selector == nil {
		return ""
	}
	return strings.ToLower(selector[1])
}

// elementLoop is what runs for each selected element, and the names the element goes by there.
type elementLoop struct {
	body      *ast.Node
	elements  map[string]bool
	labelOnly bool
}

// collectionOf climbs over what keeps the same elements: parentheses, type assertions, `Array.from(x)` and `[...x]`.
func collectionOf(node *ast.Node) *ast.Node {
	for parent := node.Parent; parent != nil; parent = node.Parent {
		switch {
		case ast.IsParenthesizedExpression(parent), parent.Kind == ast.KindAsExpression, parent.Kind == ast.KindNonNullExpression:
		case ast.IsCallExpression(parent) && propertyChain(parent.AsCallExpression().Expression) == "Array.from" &&
			len(parent.AsCallExpression().Arguments.Nodes) == 1:
		case parent.Kind == ast.KindSpreadElement && ast.IsArrayLiteralExpression(parent.Parent) &&
			len(parent.Parent.AsArrayLiteralExpression().Elements.Nodes) == 1:
			parent = parent.Parent
		default:
			return node
		}
		node = parent
	}
	return node
}

// loopsOver finds the loops over the selected elements, directly or through the variable that holds them.
func loopsOver(selection *ast.Node) []elementLoop {
	collection := collectionOf(selection)
	declaration := collection.Parent
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return directLoop(collection)
	}
	scope := ast.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
	name := declaration.Name().Text()
	if reused(scope, name) {
		return nil
	}
	var loops []elementLoop
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node.Text() == name && node != declaration.Name() {
			loops = append(loops, directLoop(collectionOf(node))...)
		}
		node.ForEachChild(visit)
		return false
	}
	scope.ForEachChild(visit)
	return loops
}

// reused is true when the name is declared twice or assigned in the scope, so a later use may mean something else.
func reused(scope *ast.Node, name string) bool {
	declarations, assigned := 0, false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		switch {
		case (ast.IsVariableDeclaration(node) || node.Kind == ast.KindParameter || node.Kind == ast.KindBindingElement) && declares(node, name):
			declarations++
		case ast.IsBinaryExpression(node):
			binary := node.AsBinaryExpression()
			assigned = assigned || binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(binary.Left) && binary.Left.Text() == name
		}
		node.ForEachChild(visit)
		return false
	}
	scope.ForEachChild(visit)
	return assigned || declarations > 1
}

func declares(node *ast.Node, name string) bool {
	declared := node.Name()
	return declared != nil && ast.IsIdentifier(declared) && declared.Text() == name
}

// directLoop reads `for (const element of x)`, `x.forEach(callback)` and `x.each(callback)`.
func directLoop(collection *ast.Node) []elementLoop {
	parent := collection.Parent
	if parent.Kind == ast.KindForOfStatement && parent.AsForInOrOfStatement().Expression == collection {
		list := parent.AsForInOrOfStatement().Initializer
		if list.Kind != ast.KindVariableDeclarationList {
			return nil
		}
		name := list.AsVariableDeclarationList().Declarations.Nodes[0].Name()
		return newElementLoop(parent.AsForInOrOfStatement().Statement, name)
	}
	if !ast.IsPropertyAccessExpression(parent) || !ast.IsCallExpression(parent.Parent) || len(parent.Parent.AsCallExpression().Arguments.Nodes) != 1 {
		return nil
	}
	callback := parent.Parent.AsCallExpression().Arguments.Nodes[0]
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	parameters := callback.Parameters()
	switch parent.Name().Text() {
	case "forEach":
		if len(parameters) > 0 {
			return newElementLoop(callback.Body(), parameters[0].Name())
		}
	case "each":
		// jQuery gives the element as `this` and as the second argument.
		if len(parameters) > 1 {
			return newElementLoop(callback.Body(), parameters[1].Name())
		}
		return newElementLoop(callback.Body(), nil)
	}
	return nil
}

func newElementLoop(body, name *ast.Node) []elementLoop {
	loop := elementLoop{body: body, elements: map[string]bool{}}
	switch {
	case name == nil:
		loop.elements["this"] = true
	case ast.IsIdentifier(name):
		loop.elements[name.Text()] = true
	default:
		return nil
	}
	return []elementLoop{loop}
}

// writesMessageOf is true when every visited element gets the message that its attribute names.
func (loop elementLoop) writesMessageOf(attribute string) bool {
	keys, messages := map[string]bool{}, map[string]bool{}
	written := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		switch {
		case ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()):
			initial := node.AsVariableDeclaration().Initializer
			switch name := node.Name().Text(); {
			case initial == nil:
			case loop.isWrapped(initial):
				loop.elements[name] = true
			case loop.readsKey(initial, attribute, keys):
				keys[name] = true
			case loop.looksUp(initial, attribute, keys, messages):
				messages[name] = true
			}
		default:
			if value := loop.writtenValue(node); value != nil && loop.looksUp(value, attribute, keys, messages) && loop.alwaysWrites(node) {
				written = true
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(loop.body)
	return written
}

func unwrapped(node *ast.Node) *ast.Node {
	for ast.IsParenthesizedExpression(node) || node.Kind == ast.KindAsExpression || node.Kind == ast.KindNonNullExpression {
		node = node.Expression()
	}
	return node
}

// isElement reads the visited element, or jQuery's wrapping of it.
func (loop elementLoop) isElement(node *ast.Node) bool {
	node = unwrapped(node)
	if node.Kind == ast.KindThisKeyword {
		return loop.elements["this"]
	}
	return ast.IsIdentifier(node) && loop.elements[node.Text()] || loop.isWrapped(node)
}

func (loop elementLoop) isWrapped(node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	call := node.AsCallExpression()
	name := scriptCalledName(call)
	return (name == "$" || name == "jQuery") && ast.IsIdentifier(call.Expression) && len(call.Arguments.Nodes) == 1 &&
		loop.isElement(call.Arguments.Nodes[0])
}

// readsKey reads `element.getAttribute('key')`, `element.attr('key')`, `element.data('x')` and `element.dataset.x`.
func (loop elementLoop) readsKey(node *ast.Node, attribute string, keys map[string]bool) bool {
	node = unwrapped(node)
	switch {
	case ast.IsIdentifier(node):
		return keys[node.Text()]
	case ast.IsPropertyAccessExpression(node):
		owner := unwrapped(node.AsPropertyAccessExpression().Expression)
		return ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "dataset" &&
			loop.isElement(owner.AsPropertyAccessExpression().Expression) && dataAttributeName(node.Name().Text()) == attribute
	case ast.IsCallExpression(node):
		call := node.AsCallExpression()
		if !ast.IsPropertyAccessExpression(call.Expression) || len(call.Arguments.Nodes) != 1 ||
			!loop.isElement(call.Expression.AsPropertyAccessExpression().Expression) {
			return false
		}
		method, argument := call.Expression.Name().Text(), strings.ToLower(literalText(call.Arguments.Nodes[0]))
		return (method == "getAttribute" || method == "attr") && argument == attribute || method == "data" && "data-"+argument == attribute
	}
	return false
}

func dataAttributeName(property string) string {
	var name strings.Builder
	name.WriteString("data-")
	for _, letter := range property {
		if unicode.IsUpper(letter) {
			name.WriteByte('-')
		}
		name.WriteRune(unicode.ToLower(letter))
	}
	return name.String()
}

// looksUp reads `translate(key)` and `messages[key]`.
func (loop elementLoop) looksUp(node *ast.Node, attribute string, keys, messages map[string]bool) bool {
	node = unwrapped(node)
	switch {
	case ast.IsIdentifier(node):
		return messages[node.Text()]
	case ast.IsElementAccessExpression(node):
		access := node.AsElementAccessExpression()
		return namesMessages(access.Expression) && loop.readsKey(access.ArgumentExpression, attribute, keys)
	case ast.IsCallExpression(node):
		call := node.AsCallExpression()
		return namesMessages(call.Expression) && slices.ContainsFunc(call.Arguments.Nodes, func(argument *ast.Node) bool {
			return loop.readsKey(argument, attribute, keys)
		})
	}
	return false
}

// namesMessages judges a function or table by its own name, since its owner may hold other things than messages.
func namesMessages(node *ast.Node) bool {
	written := calledText(node)
	name := written[strings.LastIndex(written, ".")+1:]
	if name == "get" {
		name = written
	}
	return !otherLookup.MatchString(written) && messageTable.MatchString(name)
}

// calledText is "this.lang.translate" or "labels" as written, for names and their members.
func calledText(node *ast.Node) string {
	switch {
	case ast.IsIdentifier(node):
		return node.Text()
	case node.Kind == ast.KindThisKeyword:
		return "this"
	case ast.IsPropertyAccessExpression(node):
		return calledText(node.AsPropertyAccessExpression().Expression) + "." + node.Name().Text()
	}
	return ""
}

// writtenValue is what the node puts into the visited element as its text or label, or nil.
func (loop elementLoop) writtenValue(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsPropertyAccessExpression(binary.Left) ||
			!loop.isElement(binary.Left.AsPropertyAccessExpression().Expression) {
			return nil
		}
		target := binary.Left.Name().Text()
		if target == "ariaLabel" || !loop.labelOnly && slices.Contains([]string{"textContent", "innerText", "innerHTML"}, target) {
			return binary.Right
		}
		return nil
	}
	if !ast.IsCallExpression(node) {
		return nil
	}
	call := node.AsCallExpression()
	if !ast.IsPropertyAccessExpression(call.Expression) || !loop.isElement(call.Expression.AsPropertyAccessExpression().Expression) {
		return nil
	}
	arguments := call.Arguments.Nodes
	switch method := call.Expression.Name().Text(); {
	case !loop.labelOnly && (method == "text" || method == "html") && len(arguments) == 1:
		return arguments[0]
	case (method == "setAttribute" || method == "attr") && len(arguments) == 2 && literalText(arguments[0]) == "aria-label":
		return arguments[1]
	}
	return nil
}

// alwaysWrites is false for a write behind a condition, other than the final branch of a choice that takes other
// elements, and for one that an earlier return or continue can skip.
func (loop elementLoop) alwaysWrites(write *ast.Node) bool {
	for node := write; node != loop.body; node = node.Parent {
		switch parent := node.Parent; parent.Kind {
		case ast.KindExpressionStatement, ast.KindBlock:
		case ast.KindIfStatement:
			choice := parent.AsIfStatement()
			if node != choice.ElseStatement || !loop.takesOtherElements(choice.Expression) {
				return false
			}
		default:
			return node == loop.body
		}
	}
	return !leavesBefore(loop.body, write.Pos())
}

// takesOtherElements is true when the condition holds only for elements that are neither a button nor a link:
// another tag name, or a place in the head.
func (loop elementLoop) takesOtherElements(condition *ast.Node) bool {
	condition = unwrapped(condition)
	if ast.IsCallExpression(condition) {
		call := condition.AsCallExpression()
		return ast.IsPropertyAccessExpression(call.Expression) && call.Expression.Name().Text() == "closest" &&
			loop.isElement(call.Expression.AsPropertyAccessExpression().Expression) &&
			len(call.Arguments.Nodes) == 1 && literalText(call.Arguments.Nodes[0]) == "head"
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return loop.takesOtherElements(binary.Left) || loop.takesOtherElements(binary.Right)
	case ast.KindBarBarToken:
		return loop.takesOtherElements(binary.Left) && loop.takesOtherElements(binary.Right)
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
		return loop.comparesOtherTag(binary.Left, binary.Right) || loop.comparesOtherTag(binary.Right, binary.Left)
	}
	return false
}

func (loop elementLoop) comparesOtherTag(read, literal *ast.Node) bool {
	read = unwrapped(read)
	if !ast.IsPropertyAccessExpression(read) || !loop.isElement(read.AsPropertyAccessExpression().Expression) ||
		!slices.Contains([]string{"localName", "tagName", "nodeName"}, read.Name().Text()) {
		return false
	}
	tag := strings.ToLower(literalText(literal))
	return tag != "" && tag != "a" && tag != "button"
}

func leavesBefore(body *ast.Node, position int) bool {
	found := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() >= position || ast.IsFunctionLike(node) {
			return false
		}
		leaves := node.Kind == ast.KindReturnStatement || node.Kind == ast.KindContinueStatement || node.Kind == ast.KindBreakStatement
		found = found || leaves && node.End() <= position
		node.ForEachChild(visit)
		return false
	}
	body.ForEachChild(visit)
	return found
}
