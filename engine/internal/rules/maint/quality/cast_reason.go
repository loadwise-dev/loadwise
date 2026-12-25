package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const explainedCastReason = "The comment at this cast says why the types of an imported package do not fit here."

// shortestReason counts the comment marker: `// Cast required` says that there is a cast, not why.
const shortestReason = 7

var (
	// The comment has to speak of the types or of the cast itself; the `.ts` of a file name does not.
	castSubject = jsre.MustCompile(`(?<!\.)\b(?:type[- ](?:safe(?:ty)?|assertions?|cast(?:s|ing)?|check(?:s|er|ing)?|defs?|definitions?|declarations?|inference|errors?)|typings?|typescript|tsc?|cast(?:s|ed|ing)?|generics?|(?:inferred|declared|option|return|union|parameter|prop|library|upstream) types?)\b|@types\/`, "i")
	// It also has to give a cause or name a mismatch. "Cast to the row type" and "cast required" only repeat the code.
	castCause = jsre.MustCompile(`\b(?:because|since|due to|workaround|conflicts?|mismatch(?:es)?|incompatible|wrong(?:ly)?|incorrect(?:ly)?|missing|lacks?|undocumented|declares|wider|narrower|stricter|looser|differs?|different|(?:can|ca|could|does|do|is|are|wo|will|would)(?:not| not|n['’]t)|unable)\b`, "i")
	bareTask  = jsre.MustCompile(`^\/[/*]+\s*@?(?:TODO|FIXME|HACK|XXX)\b`, "i")
	// A task still explains the cast when it says what is wrong with the types, not only what to do later.
	typeDefect = jsre.MustCompile(`\b(?:because|since|due to|conflicts?|mismatch(?:es)?|incompatible|wrong(?:ly)?|incorrect(?:ly)?|lacks?|undocumented|(?:does|do|is|are)(?: not|n['’]t))\b`, "i")
	// The declarations of DefinitelyTyped and of TypeScript itself belong to nobody's project.
	sharedDeclarations = jsre.MustCompile(`@types\/|\blib\.(?:dom|es\w+|d\.ts)\b`, "i")
	linkedVersion      = jsre.MustCompile(`^(?:workspace|link|file|portal):|^\*$`, "")
	commentWord        = jsre.MustCompile(`[^\w$@/.-]+`, "")
)

// castIsExplained is whether a comment right above the code that holds the cast, or at the end of its last line, says
// why the types of a package do not fit. A mismatch inside the project stays visible: its types can be corrected.
func castIsExplained(source *ast.SourceFile, assertion *ast.Node, dependencies func() map[string]bool) bool {
	explainsCast := func(comment string) bool {
		return blamesTypes(comment) && namesPackageTypes(source, comment, dependencies)
	}
	if explainsCast(trailingComment(source, assertion)) {
		return true
	}
	for node := assertion; node != nil && !ast.IsSourceFile(node); node = node.Parent {
		if startsItsLine(source, tsx.Start(source, node)) && explainsCast(commentAbove(source, node)) {
			return true
		}
		if holdsOneCast(node) {
			continue
		}
		return false
	}
	return false
}

// holdsOneCast is whether a comment above the parent still speaks about this node: expressions belong to their
// statement, and a function whose body is one statement is described by its own comment.
func holdsOneCast(node *ast.Node) bool {
	parent := node.Parent
	if parent == nil || ast.IsSourceFile(parent) {
		return false
	}
	if ast.IsBlock(parent) {
		return len(parent.Statements()) == 1 && ast.IsFunctionLike(parent.Parent)
	}
	if ast.IsBlock(node) {
		return ast.IsFunctionDeclaration(parent) || ast.IsMethodDeclaration(parent)
	}
	return !ast.IsStatement(node) && !ast.IsClassElement(node) && !ast.IsJsxAttributeLike(node) && !ast.IsObjectLiteralElement(node)
}

func blamesTypes(comment string) bool {
	// A suppression next to the cast explains the compiler error it hides, not the cast.
	if comment == "" || hasWatchedDirective(comment) || lintDirectiveComment.Test(comment) || !castSubject.Test(comment) || !castCause.Test(comment) {
		return false
	}
	if len(strings.Fields(comment)) < shortestReason {
		return false
	}
	return !bareTask.Test(comment) || typeDefect.Test(comment)
}

// namesPackageTypes is whether the comment names a package that the file imports, or something imported from it.
func namesPackageTypes(source *ast.SourceFile, comment string, dependencies func() map[string]bool) bool {
	if sharedDeclarations.Test(comment) {
		return true
	}
	words := map[string]bool{}
	for _, word := range commentWord.Split(comment) {
		word = strings.TrimRight(word, ".-/")
		words[word] = true
		// `Readable.fromWeb` speaks of `Readable`.
		owner, _, _ := strings.Cut(word, ".")
		words[owner] = true
		words[strings.ToLower(word)] = true
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) || !namesImport(words, statement) {
			continue
		}
		module := statement.ModuleSpecifier().Text()
		if strings.HasPrefix(module, "node:") {
			return true
		}
		if dependencies()[system.PackageNameOf(module)] {
			return true
		}
	}
	return false
}

func namesImport(words map[string]bool, statement *ast.Node) bool {
	scope, name, scoped := strings.Cut(system.PackageNameOf(statement.ModuleSpecifier().Text()), "/")
	if words[scope] || scoped && (words[scope[1:]] || words[scope+"/"+name]) {
		return true
	}
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return false
	}
	if clause.Name() != nil && words[clause.Name().Text()] && isCodeName(clause.Name().Text()) {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil || !ast.IsNamedImports(bindings) {
		return false
	}
	return slices.ContainsFunc(bindings.Elements(), func(element *ast.Node) bool {
		return words[element.Name().Text()] && isCodeName(element.Name().Text())
	})
}

// isCodeName keeps an import such as `get` or `value` from matching the English word.
func isCodeName(name string) bool {
	return strings.ToLower(name) != name
}

// installedDependencies are the packages that the manifests from the folder up to the repository root install from a
// registry. The types of a linked workspace package can be corrected in the project.
func installedDependencies(fileSystem vfs.FS, directory string) map[string]bool {
	installed := map[string]bool{}
	_, _ = nearest(fileSystem, directory, func(folder string) (bool, bool) {
		manifest := readJson(fileSystem, tspath.CombinePaths(folder, "package.json"))
		for _, field := range []string{"dependencies", "devDependencies", "peerDependencies"} {
			versions, _ := manifest[field].(map[string]any)
			for name, version := range versions {
				if text, isText := version.(string); isText && !linkedVersion.Test(text) {
					installed[name] = true
				}
			}
		}
		return false, false
	})
	return installed
}

// commentAbove is the text of the comment lines that end on the line above the node, without lint directives.
func commentAbove(source *ast.SourceFile, node *ast.Node) string {
	text := source.Text()
	below := tsx.ECMALine(source, tsx.Start(source, node))
	var comments []ast.CommentRange
	for comment := range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
		comments = append(comments, comment)
	}
	var lines []string
	for index := len(comments) - 1; index >= 0; index-- {
		comment := comments[index]
		if tsx.ECMALine(source, comment.End())+1 != below || !startsItsLine(source, comment.Pos()) {
			break
		}
		below = tsx.ECMALine(source, comment.Pos())
		if content := text[comment.Pos():comment.End()]; !lintDirectiveComment.Test(content) {
			lines = append([]string{content}, lines...)
		}
	}
	return strings.Join(lines, "\n")
}

// trailingComment is the comment that closes the last line of the node, after nothing but closing punctuation.
func trailingComment(source *ast.SourceFile, node *ast.Node) string {
	text := source.Text()[node.End():]
	if lineEnd := strings.IndexAny(text, "\r\n"); lineEnd >= 0 {
		text = text[:lineEnd]
	}
	start := strings.Index(text, "//")
	if start < 0 || strings.Trim(jskit.Trim(text[:start]), ");,}]> ") != "" {
		return ""
	}
	return text[start:]
}
