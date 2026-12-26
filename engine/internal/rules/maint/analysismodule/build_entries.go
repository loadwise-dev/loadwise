package analysismodule

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func tsdownEntries(source *ast.SourceFile) []string {
	options := exportedConfigOptions(source, "tsdown")
	if options == nil {
		return nil
	}
	configs := []*ast.Node{options}
	if ast.IsArrayLiteralExpression(options) {
		configs = options.Elements()
	}
	var paths []string
	for _, config := range configs {
		if !ast.IsObjectLiteralExpression(config) {
			continue
		}
		// A spread before entry supplies defaults. One after it may replace the entry.
		var entry *ast.Node
		for _, item := range config.Properties() {
			if !ast.IsPropertyAssignment(item) || ast.IsComputedPropertyName(item.Name()) {
				entry = nil
			} else if item.Name().Text() == "cwd" {
				entry = nil
				break
			} else if item.Name().Text() == "entry" {
				entry = outerExpression(item.Initializer())
			}
		}
		if entry == nil {
			continue
		}
		values := []*ast.Node{entry}
		if ast.IsArrayLiteralExpression(entry) {
			values = entry.Elements()
		}
		for _, value := range values {
			if !ast.IsObjectLiteralExpression(value) {
				paths = append(paths, literalStrings(value)...)
				continue
			}
			for _, file := range configFields(value) {
				paths = append(paths, literalStrings(file)...)
			}
		}
	}
	return paths
}

func requiresModule(node *ast.Node, module string) bool {
	return node != nil && ast.IsRequireCall(node, true) && !architecture.IsLoaderShadowed(node.Expression()) &&
		tsx.Arguments(node)[0].Text() == module
}

func webpackLauncher(script any) string {
	command, _ := script.(string)
	if args, crossEnv := strings.CutPrefix(command, "cross-env "); crossEnv {
		words := strings.Fields(args)
		for len(words) > 0 && strings.Contains(words[0], "=") {
			words = words[1:]
		}
		command = strings.Join(words, " ")
	}
	target, found := nodeScript(command)
	if !found || platformIsAbsolute(target) || strings.HasPrefix(path.Clean(target), "../") {
		return ""
	}
	return target
}

func webpackLauncherEntries(fs vfs.FS, root, directory string, scripts []any, known *jskit.Set[string]) []string {
	var entries []string
	seen := map[string]bool{}
	for _, script := range scripts {
		target := webpackLauncher(script)
		file := path.Join(directory, target)
		if target == "" || seen[file] || !known.Has(file) {
			continue
		}
		seen[file] = true
		absolute := platformJoin(root, file)
		if size, _ := fileSizeOf(fs, absolute); size <= 0 || size > maintanalysis.MaxConsumerBytes {
			continue
		}
		text := readFile(fs, absolute)
		if text == nil || !strings.Contains(*text, ".entry") || !strings.Contains(*text, "webpack") {
			continue
		}
		for _, entry := range webpackPrepends(createSourceFile(absolute, *text)) {
			if source := path.Join(path.Dir(file), entry); known.Has(source) {
				entries = append(entries, source)
			}
		}
	}
	return entries
}

// Match an entry list prepended to a config that actually reaches webpack().
func webpackPrepends(source *ast.SourceFile) []string {
	compiled := map[*ast.Node]int{}
	var assignments []*ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && len(tsx.Arguments(node)) > 0 &&
			requiresModule(architecture.ResolvedPath(node.Expression()), "webpack") {
			compiled[architecture.ResolvedPath(tsx.Arguments(node)[0])] = node.Pos()
		}
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			assignments = append(assignments, node)
		}
		return node.ForEachChild(visit)
	}
	source.AsNode().ForEachChild(visit)
	var paths []string
	for _, assignment := range assignments {
		left, right := assignment.AsBinaryExpression().Left, assignment.AsBinaryExpression().Right
		if !ast.IsElementAccessExpression(left) || !ast.IsPropertyAccessExpression(left.Expression()) ||
			left.Expression().Name().Text() != "entry" || !ast.IsStringLiteralLike(left.AsElementAccessExpression().ArgumentExpression) {
			continue
		}
		config := architecture.ResolvedPath(left.Expression().Expression())
		if compiled[config] < assignment.End() || !ast.IsCallExpression(right) || len(tsx.Arguments(right)) != 1 ||
			tsx.Text(source, left) != tsx.Text(source, tsx.Arguments(right)[0]) {
			continue
		}
		method := right.Expression()
		if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "concat" || !ast.IsArrayLiteralExpression(method.Expression()) {
			continue
		}
		for _, item := range method.Expression().Elements() {
			if file := webpackRequest(item); file != "" {
				paths = append(paths, file)
			}
		}
	}
	return paths
}

func webpackRequest(call *ast.Node) string {
	if !callsNodePath(call) {
		return ""
	}
	if file, ok := relativePathCall(call); ok {
		target, _, _ := strings.Cut(file, "?")
		return target
	}
	// The resource must be literal. Only the query can contain substitutions.
	args := tsx.Arguments(call)
	if len(args) == 2 && ast.IsIdentifier(args[0]) && args[0].Text() == "__dirname" && ast.IsTemplateExpression(args[1]) {
		target, _, query := strings.Cut(args[1].AsTemplateExpression().Head.Text(), "?")
		if query && !platformIsAbsolute(target) {
			return target
		}
	}
	return ""
}

// Gulpfiles often use var declarations inside an IIFE. Restrict those to
// single bindings in scope and reject reassigned lists and shadowed names.
func gulpEntries(source *ast.SourceFile) []string {
	bindings := map[string]*ast.Node{}
	var calls []*ast.Node
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && architecture.IntroducesBinding(node) {
			if _, exists := bindings[node.Text()]; !exists && ast.IsVariableDeclaration(node.Parent) {
				bindings[node.Text()] = node
			} else {
				bindings[node.Text()] = nil
			}
		} else if ast.IsAssignmentExpression(node, false) {
			target := node.AsBinaryExpression().Left
			for ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target) {
				target = target.Expression()
			}
			if ast.IsIdentifier(target) {
				bindings[target.Text()] = nil
			}
		}
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
			node.Expression().Name().Text() == "src" && len(tsx.Arguments(node)) != 0 {
			calls = append(calls, node)
		}
	})
	initializer := func(node *ast.Node) *ast.Node {
		if !ast.IsIdentifier(node) {
			return nil
		}
		name := bindings[node.Text()]
		if name == nil || name.End() > node.Pos() {
			return nil
		}
		scope := architecture.BindingScope(name)
		if tsx.FindAncestor(node, func(parent *ast.Node) bool { return parent == scope }) == nil {
			return nil
		}
		return name.Parent.Initializer()
	}
	var paths []string
	for _, call := range calls {
		if !requiresModule(initializer(call.Expression().Expression()), "gulp") {
			continue
		}
		args := tsx.Arguments(call)
		if len(args) > 1 {
			if options := configFields(args[1]); options == nil || options["cwd"] != nil || options["root"] != nil {
				continue
			}
		}
		list := args[0]
		if ast.IsPropertyAccessExpression(list) {
			list = configFields(initializer(list.Expression()))[list.Name().Text()]
		}
		if list != nil {
			paths = append(paths, literalStrings(list)...)
		}
	}
	return paths
}

func thinkRoot(exported *ast.Node) string {
	if exported == nil {
		return ""
	}
	var root string
	maintanalysis.WalkNodes(exported, func(node *ast.Node) {
		if !ast.IsNewExpression(node) || len(tsx.Arguments(node)) != 1 ||
			!requiresModule(architecture.ResolvedPath(node.Expression()), "thinkjs") {
			return
		}
		if folder, ok := nodePathCall(configFields(tsx.Arguments(node)[0])["APP_PATH"]); ok {
			root = path.Clean(folder)
		}
	})
	return root
}

func addThinkEntries(fs vfs.FS, root, directory string, known *jskit.Set[string], explicit map[string]bool) {
	read := func(file string) *ast.Node {
		if !known.Has(file) {
			return nil
		}
		absolute := platformJoin(root, file)
		if size, _ := fileSizeOf(fs, absolute); size <= 0 || size > maintanalysis.MaxConsumerBytes {
			return nil
		}
		return commonJSValue(parseScript(fs, absolute))
	}
	folder := thinkRoot(read(path.Join(directory, "index.js")))
	if folder == "" || folder == ".." || strings.HasPrefix(folder, "../") || platformIsAbsolute(folder) {
		return
	}
	app := path.Join(directory, folder)
	list := read(path.Join(app, "config/middleware.js"))
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return
	}
	for _, name := range []string{"router.js", "extend.js"} {
		file := path.Join(app, "config", name)
		if known.Has(file) {
			explicit[file] = true
		}
	}
	usesControllers := false
	for _, item := range list.Elements() {
		if name := configFields(item)["handle"]; name != nil && ast.IsStringLiteralLike(name) && path.Base(name.Text()) == name.Text() {
			file := path.Join(app, "middleware", name.Text()+".js")
			if known.Has(file) {
				explicit[file] = true
			}
		}
		if ast.IsStringLiteralLike(item) && item.Text() == "controller" {
			usesControllers = true
		}
	}
	if !usesControllers {
		return
	}
	prefix := app + "/controller/"
	for _, file := range known.Values() {
		if !strings.HasPrefix(file, prefix) || !strings.HasSuffix(file, ".js") {
			continue
		}
		if value := read(file); value != nil && ast.IsClassExpression(value) {
			explicit[file] = true
		}
	}
}
