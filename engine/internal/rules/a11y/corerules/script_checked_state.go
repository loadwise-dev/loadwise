package corerules

import (
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A script may select elements by a data attribute and write their checked state. The loop proves it, because it
// visits every element with the attribute and writes the state without a condition or an event to wait for.

const scriptCheckedStateReason = "A script in this package selects elements by one of this element's data attributes and writes aria-checked on each of them. Check that the script handles this page and runs before the control is used."

const checkedAttributeName = "aria-checked"

// checkedWrite is a data attribute whose elements get a checked state. container is the id of the element the script
// searches inside, "" when it searches the whole page.
type checkedWrite struct{ attribute, container string }

var checkedWritesKey = rule.NewKey[*sync.Map]("a11y.package-checked-writes")

type checkedWritesMemo struct{}

// checkedByScript is true when a script the page loads, or one of its package, writes the element's checked state.
func checkedByScript(element *template.MarkupElement, context *RuleContext) bool {
	if context.FileSystem == nil || !isAbsolutePath(context.Document.File) || !hasDataHook(element) {
		return false
	}
	writes := context.Document.Memo(checkedWritesMemo{}, func() any {
		return documentCheckedWrites(context)
	}).(map[checkedWrite]bool)
	for write := range writes {
		if slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool { return attribute.Name == write.attribute }) &&
			insideContainer(element, context.Ancestors, write.container) {
			return true
		}
	}
	return false
}

// hasDataHook keeps the package from being read for an element no such loop could select. Attributes that pages use
// for many things prove nothing.
func hasDataHook(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.HasPrefix(attribute.Name, "data-") && !slices.Contains(everydayAttributes, attribute.Name)
	})
}

func insideContainer(element *template.MarkupElement, ancestors []*template.MarkupElement, container string) bool {
	if container == "" {
		return true
	}
	holds := func(candidate *template.MarkupElement) bool {
		id, _ := template.StaticAttributeText(candidate, "id")
		return id == container
	}
	return holds(element) || slices.ContainsFunc(ancestors, holds)
}

func documentCheckedWrites(context *RuleContext) map[checkedWrite]bool {
	writes := map[checkedWrite]bool{}
	if plainHtmlFile.Test(context.Document.File) {
		for _, script := range context.Document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript) {
			addCheckedWrites(script.source, writes)
		}
	}
	for write := range packageCheckedWrites(context.FileSystem, context.Document.File) {
		writes[write] = true
	}
	return writes
}

// packageCheckedWrites reads the package's sources once per scan where programs share what they read.
func packageCheckedWrites(fileSystem vfs.FS, file string) map[checkedWrite]bool {
	directory := nearestPackage(fileSystem, file)
	if directory == "" {
		return nil
	}
	carrier, shares := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !shares || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		writes, _ := collectCheckedWrites(fileSystem, directory)
		return writes
	}
	shared := checkedWritesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(directory); ok {
		return known.(map[checkedWrite]bool)
	}
	writes, complete := collectCheckedWrites(fileSystem, directory)
	if complete {
		shared.Store(directory, writes)
	}
	return writes
}

func collectCheckedWrites(fileSystem vfs.FS, directory string) (map[checkedWrite]bool, bool) {
	writes := map[checkedWrite]bool{}
	collect := func(source string) bool {
		addCheckedWrites(source, writes)
		return false
	}
	excluded := func(path string, entry vfs.DirEntry) bool { return notPageSource(fileSystem, path, entry) }
	remaining := maxLanguageSources
	complete := true
	for _, folder := range slices.Concat(applicationFolders, translatorFolders) {
		if root := tspath.CombinePaths(directory, folder); fileSystem.DirectoryExists(root) {
			_, completeHere := searchSourceFolderExcept(fileSystem, root, &remaining, excluded, collect)
			complete = complete && completeHere
		}
	}
	return writes, complete
}

func addCheckedWrites(source string, writes map[checkedWrite]bool) {
	if !strings.Contains(source, checkedAttributeName) && !strings.Contains(source, "ariaChecked") || !quotedKeyedSelector.MatchString(source) {
		return
	}
	root := parseTranslator(source)
	if root == nil {
		return
	}
	reading := newScriptReading(root)
	// A `document` of the script's own is that of a frame or another window.
	if reading.bindings["document"] > 0 || reading.reassigned["document"] {
		return
	}
	selections := map[string]int{}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if name := selectedAttribute(node); strings.HasPrefix(name, "data-") && selections[name] < maxSelectionsPerAttribute {
			selections[name]++
			if container, known := searchedContainer(node); known && reading.writesCheckedState(node) {
				writes[checkedWrite{name, container}] = true
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
}

// writesCheckedState reads `$('[x]').attr('aria-checked', value)` and the loops over a selection.
func (reading *scriptReading) writesCheckedState(selection *ast.Node) bool {
	if parent := selection.Parent; ast.IsPropertyAccessExpression(parent) && parent.Name().Text() == "attr" && ast.IsCallExpression(parent.Parent) {
		arguments := parent.Parent.AsCallExpression().Arguments.Nodes
		return len(arguments) == 2 && literalText(arguments[0]) == checkedAttributeName && mayHoldText(arguments[1]) &&
			reading.runsUnasked(parent.Parent, map[*ast.Node]bool{})
	}
	return slices.ContainsFunc(loopsOver(selection), func(loop elementLoop) bool {
		return loop.writesChecked() && reading.runsUnasked(loop.statement(), map[*ast.Node]bool{})
	})
}

// statement is the `for` statement, or the call that takes the loop's callback.
func (loop elementLoop) statement() *ast.Node {
	if around := loop.body.Parent; !ast.IsFunctionLike(around) {
		return around
	}
	return loop.body.Parent.Parent
}

func (loop elementLoop) writesChecked() bool {
	written := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		written = written || loop.checkedValue(node) != nil && mayHoldText(loop.checkedValue(node)) && loop.alwaysWrites(node)
		node.ForEachChild(visit)
		return false
	}
	visit(loop.body)
	return written
}

// checkedValue is what the node puts into the visited element as its checked state, or nil.
func (loop elementLoop) checkedValue(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsPropertyAccessExpression(binary.Left) &&
			binary.Left.Name().Text() == "ariaChecked" && loop.isElement(binary.Left.AsPropertyAccessExpression().Expression) {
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
	method, arguments := call.Expression.Name().Text(), call.Arguments.Nodes
	if (method == "setAttribute" || method == "attr") && len(arguments) == 2 && literalText(arguments[0]) == checkedAttributeName {
		return arguments[1]
	}
	return nil
}

// searchedContainer is the id of the element that `container.querySelectorAll` searches, "" for the whole page. known
// is false for an owner that the script does not look up by id.
func searchedContainer(selection *ast.Node) (id string, known bool) {
	callee := selection.AsCallExpression().Expression
	if !ast.IsPropertyAccessExpression(callee) {
		return "", true
	}
	owner := unwrapped(callee.AsPropertyAccessExpression().Expression)
	if !ast.IsIdentifier(owner) {
		id = lookedUpID(owner)
		return id, id != ""
	}
	if owner.Text() == "document" {
		return "", true
	}
	id = heldElementID(owner)
	return id, id != ""
}
