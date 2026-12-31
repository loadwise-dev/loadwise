package analysismodule

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Most docs have no colocated code. Only open MDX pages near JSX/TSX
// siblings or below the folder of a shared _components folder.
func nearbyMDX(sources []string) func(string) bool {
	var adjacent, shared map[string]bool
	return func(file string) bool {
		if !strings.HasSuffix(file, ".mdx") {
			return false
		}
		if adjacent == nil {
			adjacent, shared = map[string]bool{}, map[string]bool{}
			for _, source := range sources {
				if !strings.HasSuffix(source, ".tsx") && !strings.HasSuffix(source, ".jsx") {
					continue
				}
				directory := path.Dir(source)
				adjacent[directory] = true
				if path.Base(directory) == "_components" {
					shared[path.Dir(directory)] = true
				}
			}
		}
		directory := path.Dir(file)
		if adjacent[directory] || len(shared) == 0 {
			return adjacent[directory]
		}
		for directory != "." && !shared[directory] {
			directory = path.Dir(directory)
		}
		return shared[directory]
	}
}

// mdxRelativeImport is an import of a project file, also from the root of a Docusaurus site.
var mdxRelativeImport = regexp.MustCompile(`^import[ \t]+(?:[\w$*,{} \t]+[ \t]from[ \t]+)?(?:"(?:\.\.?|@site)/[^"\\]+"|'(?:\.\.?|@site)/[^'\\]+')[ \t]*;?[ \t]*$`)

// Read the leading ESM blocks only. Examples in the document body (including
// fenced or indented code) are not consumers.
func mdxScript(text string) string {
	return mdxImports(text, false)
}

// compiledMDXScript also reads the imports after other content, which a page may have when a compiler is known to read it.
func compiledMDXScript(text string) string {
	return mdxImports(text, true)
}

func mdxImports(text string, wholePage bool) string {
	text = throughLastImport(withoutFrontMatter(strings.TrimPrefix(text, "\uFEFF")))
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	var script strings.Builder
	// An import can not interrupt a paragraph. Code that starts with an import or export ends at a blank line.
	startsBlock, inCode := true, false
	for len(lines) > 0 {
		line := strings.TrimRight(lines[0], " \t\r")
		length := 1
		switch {
		case line == "":
			startsBlock, inCode = true, false
		case strings.HasPrefix(line, "{/*"):
			length = linesUntil(lines, func(line string) bool { return strings.Contains(line, "*/}") })
		case startsBlock && strings.HasPrefix(line, "export "):
			inCode = true
		case startsBlock && (strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "import\t")):
			inCode = true
			length = linesUntil(lines, func(line string) bool { return line == "" || strings.ContainsAny(line, `"'`) })
			if statement := joinedLines(lines[:length]); mdxRelativeImport.MatchString(statement) {
				script.WriteString(statement)
				script.WriteByte('\n')
			}
		case inCode:
			// The rest of an export, or a comment between two imports.
		case !wholePage:
			return script.String()
		default:
			startsBlock = strings.HasPrefix(line, "#")
			if fence := openingFence.FindStringSubmatch(line); fence != nil {
				length = 1 + linesUntil(lines[1:], func(line string) bool { return closesFence(line, fence[1]+fence[2]) })
				startsBlock = true
			}
		}
		lines = lines[length:]
	}
	return script.String()
}

// throughLastImport leaves out what follows the last line that starts with an import, through the line with the end of
// that statement. Most pages hold their imports at the top, or none.
func throughLastImport(text string) string {
	last := strings.LastIndex(text, "\nimport") + 1
	if last == 0 && !strings.HasPrefix(text, "import") {
		return ""
	}
	specifier := strings.IndexAny(text[last:], `"'`)
	if specifier < 0 {
		return text
	}
	if end := strings.IndexByte(text[last+specifier:], '\n'); end >= 0 {
		return text[:last+specifier+end]
	}
	return text
}

// openingFence is the mark that opens a code block, also as the start of a list item. More backticks later in the line
// make it code within a paragraph.
var openingFence = regexp.MustCompile("^[ \t]*(?:(?:[-*+]|[0-9]+[.)])[ \t]+)*(?:(`{3,})[^`]*|(~{3,}).*)$")

// closesFence is whether a line only repeats the mark that opened a code block, at least as often.
func closesFence(line, fence string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == ""
}

// withoutFrontMatter is empty when the front matter never ends.
func withoutFrontMatter(text string) string {
	start, body, _ := strings.Cut(text, "\n")
	if strings.TrimSuffix(start, "\r") != "---" {
		return text
	}
	for {
		line, rest, more := strings.Cut(body, "\n")
		if !more {
			return ""
		}
		if strings.TrimSuffix(line, "\r") == "---" {
			return rest
		}
		body = rest
	}
}

// linesUntil counts the lines up to and including the first that ends a block, or all of them.
func linesUntil(lines []string, ends func(line string) bool) int {
	for index, line := range lines {
		if ends(strings.TrimRight(line, " \t\r")) {
			return index + 1
		}
	}
	return len(lines)
}

func joinedLines(lines []string) string {
	trimmed := make([]string, len(lines))
	for index, line := range lines {
		trimmed[index] = strings.TrimRight(line, " \t\r")
	}
	return strings.Join(trimmed, " ")
}

// Markdown becomes executable only in projects that configure it as a
// component. Resolve the existing bundler glob before opening any page.
func markdownComponents(project scannedProject, files projectFiles, input rootunused.UnusedModulesInput) []string {
	var callers, directories []string
	var loads []model.ModuleUsage
	for index := range input.Usages {
		var globCalls map[[2]int]bool
		for _, site := range input.Usages[index].DynamicUnresolved {
			if site.FileMatch == nil || site.FileMatch.Kind != model.FileMatchKindGlob ||
				!slices.ContainsFunc(site.FileMatch.Include, func(pattern string) bool { return strings.HasSuffix(pattern, ".md") }) {
				continue
			}
			// Check the processor only when a Markdown glob exists, before rereading callers.
			if directories == nil {
				directories = markdownDirectories(project, files)
			}
			if len(directories) == 0 {
				return nil
			}
			if globCalls == nil {
				globCalls = plainGlobCalls(parseScript(project.fileSystem, platformJoin(project.root, input.Files[index])))
			}
			if !globCalls[[2]int{site.Line, site.Column}] {
				continue
			}
			callers = append(callers, input.Files[index])
			loads = append(loads, model.ModuleUsage{DynamicUnresolved: []model.DynamicLoadSite{site}})
		}
	}
	if len(loads) == 0 {
		return nil
	}

	for _, file := range files.inventory {
		if strings.HasSuffix(file, ".md") && (slices.Contains(directories, ".") || insideAny(file, directories)) {
			callers = append(callers, file)
		}
	}
	var matched []string
	for _, item := range architecture.FileMatchImports(callers, loads, directories) {
		if strings.HasSuffix(item.To, ".md") {
			matched = append(matched, item.To)
		}
	}
	return matched
}

func markdownDirectories(project scannedProject, files projectFiles) []string {
	var directories []string
	for _, file := range files.jsFiles {
		if strings.HasPrefix(path.Base(file), "svelte.config.") && enablesMarkdown(parseScript(project.fileSystem, platformJoin(project.root, file))) {
			directories = append(directories, path.Dir(file))
		}
	}
	return directories
}

// FileMatch resolves paths but cannot distinguish raw or URL imports from
// executable modules. Limit this to glob calls without any options.
func plainGlobCalls(source *ast.SourceFile) map[[2]int]bool {
	positions := map[[2]int]bool{}
	if source == nil {
		return positions
	}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) && len(tsx.Arguments(node)) == 1 {
			line, column := tsx.ECMALineAndCharacter(source, tsx.Start(source, node))
			positions[[2]int{line + 1, column + 1}] = true
		}
	})
	return positions
}

func enablesMarkdown(source *ast.SourceFile) bool {
	if source == nil {
		return false
	}
	processor := nodeImport(source, "mdsvex", "mdsvex", false)
	options := configFields(defaultConfigValue(source))
	preprocess := options["preprocess"]
	if processor == nil || !listsMarkdown(options) || preprocess == nil || !ast.IsArrayLiteralExpression(preprocess) {
		return false
	}
	for _, call := range preprocess.Elements() {
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != processor.Text() {
			continue
		}
		if len(tsx.Arguments(call)) == 1 && listsMarkdown(configFields(tsx.Arguments(call)[0])) {
			return true
		}
	}
	return false
}

func listsMarkdown(options map[string]*ast.Node) bool {
	extensions := options["extensions"]
	return extensions != nil && slices.Contains(literalStrings(extensions), ".md")
}
