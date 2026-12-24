package analysismodule

import (
	"path"
	"regexp"
	"slices"
	"strings"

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

var mdxRelativeImport = regexp.MustCompile(`^import[ \t]+(?:[\w$*,{} \t]+[ \t]from[ \t]+)?(?:"\.\.?/[^"\\]+"|'\.\.?/[^'\\]+')[ \t]*;?[ \t]*$`)

// Read the leading ESM block only. Examples in the document body (including
// fenced or indented code) are not consumers.
func mdxScript(text string) string {
	text = strings.TrimPrefix(text, "\uFEFF")
	start, body, _ := strings.Cut(text, "\n")
	if strings.TrimSuffix(start, "\r") == "---" {
		text = body
		for {
			line, rest, ok := strings.Cut(text, "\n")
			if !ok {
				return ""
			}
			text = rest
			if strings.TrimSuffix(line, "\r") == "---" {
				break
			}
		}
	}
	var script strings.Builder
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "import ") && !strings.HasPrefix(line, "import\t") {
			break
		}
		if mdxRelativeImport.MatchString(line) {
			script.WriteString(line)
			script.WriteByte('\n')
		}
	}
	return script.String()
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
