package corerules

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var windowClasses = map[string]bool{"BrowserWindow": true, "BrowserView": true, "WebContentsView": true}

var printingCalls = []string{"printToPDF", "capturePage", "print"}

var showingCalls = []string{"show", "showInactive", "maximize", "restore", "setFullScreen", "setSimpleFullScreen", "setKiosk"}

// Calls that put a view into a window, where its bounds decide whether it is seen.
var attachingCalls = []string{"addChildView", "removeChildView", "addBrowserView", "removeBrowserView", "setBrowserView"}

type pageCall struct {
	window *ast.Node
	tail   string
}

// windowScript holds what one script says about its windows and the pages it names.
type windowScript struct {
	file         string
	names        *scriptNames
	loads        []pageCall
	members      map[string][]string    // window name -> what is read from it or from its web contents
	bounds       map[string][]*ast.Node // window name -> arguments of setBounds
	escaping     map[string]bool        // names used where other code may show the window
	loadedText   map[*ast.Node]bool     // the text inside the arguments of loads
	pageText     []*ast.Node
	setsLanguage bool // it writes the language of a document itself
}

type openingWindow struct {
	script  *windowScript
	key     scopedName
	class   string
	options *ast.Node
}

func parseScript(file, source string) *ast.SourceFile {
	kind := core.ScriptKindTS
	if strings.HasSuffix(file, "x") || strings.HasSuffix(file, "X") {
		kind = core.ScriptKindTSX
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/window.ts", Path: tspath.Path("/window.ts")}, source, kind)
}

func walkNodes(root *ast.Node, see func(*ast.Node)) {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		see(node)
		node.ForEachChild(visit)
		return false
	}
	visit(root)
}

func readWindowScript(file, source string) *windowScript {
	script := &windowScript{
		file: file, names: newScriptNames(), members: map[string][]string{}, bounds: map[string][]*ast.Node{},
		escaping: map[string]bool{}, loadedText: map[*ast.Node]bool{}, setsLanguage: writesDocumentLanguage(source),
	}
	var loads []*ast.Node
	walkNodes(parseScript(file, source).AsNode(), func(node *ast.Node) {
		script.names.see(node)
		script.see(node)
		if isPageLoad(node) {
			loads = append(loads, node)
		}
	})
	script.names.settle()
	for _, load := range loads {
		script.addLoad(load.AsCallExpression())
	}
	return script
}

func isPageLoad(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || len(node.AsCallExpression().Arguments.Nodes) == 0 {
		return false
	}
	callee := tsx.SkipParentheses(node.AsCallExpression().Expression)
	return ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "loadFile" || callee.Name().Text() == "loadURL")
}

func (script *windowScript) addLoad(call *ast.CallExpression) {
	target := script.names.resolved(call.Arguments.Nodes[0])
	tail := pathTail(target)
	script.loads = append(script.loads, pageCall{windowOf(tsx.SkipParentheses(call.Expression)), tail})
	if tail != "" {
		walkNodes(target, func(node *ast.Node) { script.loadedText[node] = true })
	}
}

// windowOf is the window whose member is used, also for `win.webContents.loadFile`.
func windowOf(access *ast.Node) *ast.Node {
	owner := tsx.SkipParentheses(access.Expression())
	if ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "webContents" {
		return tsx.SkipParentheses(owner.Expression())
	}
	return owner
}

func (script *windowScript) see(node *ast.Node) {
	switch node.Kind {
	case ast.KindPropertyAccessExpression:
		window := dottedName(windowOf(node))
		script.members[window] = append(script.members[window], node.Name().Text())
	case ast.KindCallExpression:
		call := node.AsCallExpression()
		callee := tsx.SkipParentheses(call.Expression)
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "setBounds" && len(call.Arguments.Nodes) > 0 {
			window := dottedName(callee.Expression())
			script.bounds[window] = append(script.bounds[window], call.Arguments.Nodes[0])
		}
	case ast.KindIdentifier:
		if letsWindowEscape(node) {
			script.escaping[node.Text()] = true
		}
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail:
		if strings.Contains(node.Text(), ".htm") {
			script.pageText = append(script.pageText, node)
		}
	}
}

// letsWindowEscape is false only for the uses of a window that cannot show it: its members, its declaration, a test for
// null and the calls that attach a view.
func letsWindowEscape(name *ast.Node) bool {
	parent := name.Parent
	switch parent.Kind {
	case ast.KindPropertyAccessExpression:
		return false
	case ast.KindVariableDeclaration:
		return parent.Initializer() == name || ast.GetCombinedModifierFlags(parent)&ast.ModifierFlagsExport != 0
	case ast.KindIfStatement, ast.KindPrefixUnaryExpression:
		return false
	case ast.KindBinaryExpression:
		operation := parent.AsBinaryExpression()
		isComparison := operation.OperatorToken.Kind >= ast.KindEqualsEqualsToken && operation.OperatorToken.Kind <= ast.KindExclamationEqualsEqualsToken
		return operation.Left != name && !isComparison
	case ast.KindCallExpression:
		callee := tsx.SkipParentheses(parent.AsCallExpression().Expression)
		return !ast.IsPropertyAccessExpression(callee) || !slices.Contains(attachingCalls, callee.Name().Text())
	}
	return true
}

// pathTail is the end of a file path as far as the code writes it out, without leading dots.
func pathTail(node *ast.Node) string {
	switch {
	case ast.IsStringLiteral(node) || ast.IsNoSubstitutionTemplateLiteral(node):
		return cleanTail(node.Text())
	case node.Kind == ast.KindTemplateExpression:
		spans := node.AsTemplateExpression().TemplateSpans.Nodes
		return cleanTail(spans[len(spans)-1].AsTemplateSpan().Literal.Text())
	case ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken:
		if right := tsx.SkipParentheses(node.AsBinaryExpression().Right); ast.IsStringLiteral(right) {
			return cleanTail(right.Text())
		}
	case ast.IsCallExpression(node):
		return cleanTail(joinedTail(node.AsCallExpression()))
	}
	return ""
}

func cleanTail(tail string) string {
	tail, _, _ = strings.Cut(tail, "?")
	tail, _, _ = strings.Cut(tail, "#")
	if tail == "" {
		return ""
	}
	tail = path.Clean(tail)
	for strings.HasPrefix(tail, "../") {
		tail = strings.TrimPrefix(tail, "../")
	}
	return strings.TrimLeft(tail, "/")
}

// joinedTail joins the literal arguments that end a call such as path.join(__dirname, "views", "a.html").
func joinedTail(call *ast.CallExpression) string {
	name := dottedName(call.Expression)
	if !strings.HasSuffix(name, "join") && !strings.HasSuffix(name, "resolve") {
		return ""
	}
	first := len(call.Arguments.Nodes)
	for first > 0 && ast.IsStringLiteral(call.Arguments.Nodes[first-1]) {
		first--
	}
	var parts []string
	for _, argument := range call.Arguments.Nodes[first:] {
		parts = append(parts, argument.Text())
	}
	return strings.Join(parts, "/")
}

// windowsOpening are the windows that load the page. There are none unless every place of the package that may open the
// page is understood: a load of an equal file name counts, since a build moves files, and so does any other mention of
// the name, except in a script that sets the language of a document itself.
func windowsOpening(scripts []*windowScript, packageDirectory, page string) []openingWindow {
	var windows []openingWindow
	found := false
	for _, script := range scripts {
		if script.namesPageElsewhere(page) {
			return nil
		}
		for _, load := range script.loads {
			if !mayLoad(load.tail, page) {
				continue
			}
			made := script.creationsOf(load.window)
			if len(made) == 0 {
				return nil
			}
			windows = append(windows, made...)
			found = found || namesPage(load.tail, script.file, packageDirectory, page)
		}
	}
	if !found {
		return nil
	}
	return windows
}

func (script *windowScript) namesPageElsewhere(page string) bool {
	return !script.setsLanguage && slices.ContainsFunc(script.pageText, func(text *ast.Node) bool {
		return !script.loadedText[text] && mayLoad(cleanTail(text.Text()), page) && !isLoneEnding(text)
	})
}

// isLoneEnding tells the ".html" in a list of file types from one that is joined to a name.
func isLoneEnding(text *ast.Node) bool {
	return ast.IsStringLiteral(text) && strings.HasPrefix(text.Text(), ".htm") && !ast.IsBinaryExpression(text.Parent)
}

// mayLoad compares file names only. A name that starts with the dot had its first part in a variable.
func mayLoad(tail, page string) bool {
	name := tspath.GetBaseFileName(tail)
	return name != "" && (name == tspath.GetBaseFileName(page) || strings.HasPrefix(name, ".htm"))
}

// namesPage: a build moves scripts, so the tail of the path has to agree. A bare file name is trusted only beside the
// script or at the root of the package.
func namesPage(tail, script, packageDirectory, page string) bool {
	if tail == "" || !strings.HasSuffix(page, "/"+tail) {
		return false
	}
	folder := tspath.GetDirectoryPath(page)
	return strings.Contains(tail, "/") || folder == tspath.GetDirectoryPath(script) || folder == packageDirectory
}

// creationsOf are all the windows a name may hold, or none when it may hold something else.
func (script *windowScript) creationsOf(name *ast.Node) []openingWindow {
	key, _ := script.names.lookup(name)
	var windows []openingWindow
	for _, value := range script.names.valuesOf(name) {
		if value.Kind != ast.KindNewExpression || !windowClasses[dottedName(value.AsNewExpression().Expression)] {
			return nil
		}
		creation := value.AsNewExpression()
		window := openingWindow{script: script, key: key, class: dottedName(creation.Expression)}
		if creation.Arguments != nil && len(creation.Arguments.Nodes) > 0 {
			window.options = script.names.resolved(creation.Arguments.Nodes[0])
		}
		windows = append(windows, window)
	}
	return windows
}

// preloadSetsLanguage requires every script the preload path may mean to write the language whenever it runs.
func (window openingWindow) preloadSetsLanguage(preloads map[string]bool) bool {
	names := window.script.names
	preload := names.property(names.property(window.preferredOptions(), "webPreferences"), "preload")
	if preload == nil {
		return false
	}
	stem := "/" + withoutExtension(pathTail(preload))
	found := false
	for file, setsLanguage := range preloads {
		if !strings.HasSuffix(withoutExtension(file), stem) {
			continue
		}
		if !setsLanguage {
			return false
		}
		found = true
	}
	return found
}

func withoutExtension(file string) string {
	return strings.TrimSuffix(file, tspath.GetAnyExtensionFromPath(file, nil, false))
}

// writesLanguageOnLoad looks for a listener that always writes the language. A preload script runs before the page is
// parsed, so what it writes at once is lost.
func writesLanguageOnLoad(statements []*ast.Node) bool {
	for _, statement := range statements {
		if mayLeave(statement) {
			return false
		}
		if statement.Kind != ast.KindExpressionStatement {
			continue
		}
		body := loadListenerBody(tsx.SkipParentheses(statement.Expression()))
		if body != nil && alwaysWritesLanguage(body.AsBlock().Statements.Nodes) {
			return true
		}
	}
	return false
}

func alwaysWritesLanguage(statements []*ast.Node) bool {
	for _, statement := range statements {
		if mayLeave(statement) {
			return false
		}
		if statement.Kind == ast.KindExpressionStatement && writesLanguage(tsx.SkipParentheses(statement.Expression())) {
			return true
		}
	}
	return false
}

// mayLeave is true when the statement can end the code around it.
func mayLeave(statement *ast.Node) bool {
	leaves := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		leaves = leaves || node.Kind == ast.KindReturnStatement || node.Kind == ast.KindThrowStatement
		node.ForEachChild(visit)
		return leaves
	}
	visit(statement)
	return leaves
}

func writesLanguage(expression *ast.Node) bool {
	if ast.IsBinaryExpression(expression) {
		assignment := expression.AsBinaryExpression()
		return assignment.OperatorToken.Kind == ast.KindEqualsToken && isDocumentLanguageTarget(assignment.Left) && mayNameLanguage(assignment.Right)
	}
	if !ast.IsCallExpression(expression) {
		return false
	}
	call := expression.AsCallExpression()
	callee, arguments := tsx.SkipParentheses(call.Expression), call.Arguments.Nodes
	return len(arguments) == 2 && ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "setAttribute" &&
		isDocumentElement(callee.Expression()) && ast.IsStringLiteral(arguments[0]) && arguments[0].Text() == "lang" && mayNameLanguage(arguments[1])
}

func mayNameLanguage(value *ast.Node) bool {
	value = tsx.SkipParentheses(value)
	isText := ast.IsStringLiteral(value) || ast.IsNoSubstitutionTemplateLiteral(value)
	return !isNoValue(value) && (!isText || strings.TrimSpace(value.Text()) != "")
}

// loadListenerBody is the block of a listener for the load of the page, not of an image or another part of it.
func loadListenerBody(expression *ast.Node) *ast.Node {
	if !ast.IsCallExpression(expression) {
		return nil
	}
	call := expression.AsCallExpression()
	arguments := call.Arguments.Nodes
	if len(arguments) < 2 || !ast.IsStringLiteral(arguments[0]) {
		return nil
	}
	switch dottedName(call.Expression) + " " + arguments[0].Text() {
	case "window.addEventListener DOMContentLoaded", "document.addEventListener DOMContentLoaded", "addEventListener DOMContentLoaded",
		"window.addEventListener load", "addEventListener load":
	default:
		return nil
	}
	listener := tsx.SkipParentheses(arguments[1])
	if !ast.IsArrowFunction(listener) && !ast.IsFunctionExpression(listener) {
		return nil
	}
	if body := listener.Body(); body != nil && ast.IsBlock(body) {
		return body
	}
	return nil
}

// isOutOfSight: an offscreen window never reaches the screen. A hidden or empty one must also be there to print or draw,
// and stay a variable that only its script uses, since many windows start hidden and are shown later.
func (window openingWindow) isOutOfSight() bool {
	names := window.script.names
	if offscreen := names.property(names.property(window.options, "webPreferences"), "offscreen"); offscreen != nil && offscreen.Kind == ast.KindTrueKeyword {
		return true
	}
	name := window.key.name
	if strings.Contains(name, ".") || window.script.escaping[name] || !window.uses(printingCalls) || window.uses(showingCalls) {
		return false
	}
	if window.class == "BrowserWindow" {
		shown := names.property(window.options, "show")
		return shown != nil && shown.Kind == ast.KindFalseKeyword
	}
	bounds := window.script.bounds[name]
	return len(bounds) > 0 && !slices.ContainsFunc(bounds, func(area *ast.Node) bool { return !names.isEmptyArea(area) })
}

func (window openingWindow) uses(calls []string) bool {
	return slices.ContainsFunc(window.script.members[window.key.name], func(member string) bool { return slices.Contains(calls, member) })
}

func (names *scriptNames) isEmptyArea(area *ast.Node) bool {
	for _, side := range []string{"width", "height"} {
		value := names.property(names.resolved(area), side)
		if value == nil || value.Kind != ast.KindNumericLiteral || value.Text() != "0" {
			return false
		}
	}
	return true
}
