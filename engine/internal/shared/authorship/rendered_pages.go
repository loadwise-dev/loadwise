package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const renderedReason = "A script that this project runs writes this page from a template, so an edit here is lost. Change the template instead."

// Fewer lines outside the placeholders would also be shared by pages that nobody rendered from the template.
const minTemplateLines = 6

var (
	commandScript = regexp.MustCompile(`[\w./-]+\.(?:py|[cm]?js|ts|rb)\b`)
	pythonImport  = regexp.MustCompile(`(?m)^(?:from|import) ([\w.]+)`)
	localImport   = regexp.MustCompile(`(?:require\(|from )['"](\.[\w./-]+)['"]`)
	writesFile    = regexp.MustCompile(`write_text|\.write\(|writeFile|outputFile|createWriteStream|shutil\.copy|copyFile|File\.write|open\([^)]*["']w`)
	quotedPath    = regexp.MustCompile("['\"`]([\\w@.$/-]+)['\"`]")
	pageLiteral   = regexp.MustCompile("(?i)(?:\"\"\"|`)[ \\t\\r\\n]*(?:<!doctype\\s+html\\b|<html\\b)")
	// A script that asks for a name, or keeps a page that exists, starts a page that people then write.
	startsPage = regexp.MustCompile(`argv\s*\[\s*[1-9]|argv\.slice|\b(?:input|prompts?)\s*\(|\b(?:readline|inquirer|enquirer|yargs|commander|minimist|parseArgs)\b|(?:require\(\s*['"]|from\s+['"])prompts['"]|add_argument\(\s*['"]\w|existsSync|\bexists\s*\(|\bisfile\s*\(|open\([^)]*['"]w?x['"]|flag:\s*['"]wx`)
	// An idempotent write guard skips writing only when the file on disk already matches
	// the newly rendered output; it does not preserve a hand-edited page.
	idempotentWriteGuard = regexp.MustCompile(`(?:fs\.)?existsSync\(\s*([^)]+?)\s*\)\s*&&\s*(?:fs\.)?readFileSync\(\s*([^,)]+?)(?:\s*,[^)]*)?\)\s*===`)
	// Placeholders that no finished page keeps.
	openPlaceholder = regexp.MustCompile(`\$\$|\{\{|\{%|<%|\$\{|__[A-Z_]+__`)
	placeholder     = regexp.MustCompile(`\$\$|\{\{|\{%|<%|%s|%\(|\$\{|\{[\w.]*\}|__[A-Z_]+__|<!--\s*[A-Z_]+\s*-->`)
)

// A pageWriter is a script that a command of the project runs, read together with the modules beside it that it imports.
type pageWriter struct {
	// The names of files and folders that stand alone in quotes, and the names of the files in quoted paths.
	named map[string]bool
	// The quoted paths of pages below a folder.
	pages []string
	// The templates among its string literals.
	literals []pageTemplate
}

type pageTemplate struct {
	fixed []string
	// The lines that hold a placeholder which no finished page keeps.
	open map[string]bool
}

// names tells whether the script writes a page of this path or into its folder. The name of the page alone is no proof,
// because an output folder often holds a page named like its source.
func (writer pageWriter) names(file string) bool {
	return writer.named[path.Base(path.Dir(file))] || slices.ContainsFunc(writer.pages, func(page string) bool {
		return file == page || strings.HasSuffix(file, "/"+page)
	})
}

// isRenderedPage wants three proofs: a command of the project runs a script that writes files, the script names this
// page or its folder, and the page repeats every fixed line of a template that the script holds or names. A page at the
// root of the project is usually the source of a build, so it does not count.
func (copies *Judge) isRenderedPage(file string) bool {
	if path.Dir(file) == "." {
		return false
	}
	text := copies.recentText(file)
	if !strings.Contains(strings.ToLower(firstBytes(text, markedBytes)), "<html") {
		return false
	}
	return slices.ContainsFunc(copies.pageWriters(), func(writer pageWriter) bool {
		return writer.names(file) && slices.ContainsFunc(copies.templatesOf(writer, file), func(template pageTemplate) bool { return template.renders(text) })
	})
}

// templatesOf returns the templates among the literals of the script, and among the pages that the script names under
// the folder of file.
func (copies *Judge) templatesOf(writer pageWriter, file string) []pageTemplate {
	templates := slices.Clone(writer.literals)
	prefix := path.Dir(file) + "/"
	for named := range writer.named {
		if !isPage(named) {
			continue
		}
		for _, other := range copies.filesByName()[named] {
			if other != file && strings.HasPrefix(other, prefix) {
				templates = append(templates, copies.templateFile(other))
			}
		}
	}
	return templates
}

func (copies *Judge) templateFile(file string) pageTemplate {
	template, known := copies.templates[file]
	if !known {
		template = readTemplate(copies.text(file))
		copies.templates[file] = template
	}
	return template
}

// readTemplate returns the zero template, which renders nothing, for a text that is no template.
func readTemplate(text string) pageTemplate {
	if !placeholder.MatchString(text) {
		return pageTemplate{}
	}
	template := pageTemplate{open: make(map[string]bool)}
	distinct := make(map[string]bool)
	for line := range strings.Lines(strings.ReplaceAll(text, "%%", "%")) {
		line = strings.TrimSpace(line)
		switch {
		case openPlaceholder.MatchString(line):
			template.open[line] = true
		case len(line) >= 4 && !placeholder.MatchString(line):
			template.fixed = append(template.fixed, line)
			distinct[line] = true
		}
	}
	if len(distinct) < minTemplateLines {
		return pageTemplate{}
	}
	return template
}

// renders: every fixed line of the template stands in the page, in the same order, and no placeholder is left. Another
// template with the same frame keeps them.
func (template pageTemplate) renders(page string) bool {
	next := 0
	for line := range strings.Lines(page) {
		line = strings.TrimSpace(line)
		if template.open[line] {
			return false
		}
		if next < len(template.fixed) && line == template.fixed[next] {
			next++
		}
	}
	return len(template.fixed) > 0 && next == len(template.fixed)
}

func (copies *Judge) filesByName() map[string][]string {
	if copies.named == nil {
		copies.named = make(map[string][]string)
		for _, file := range copies.inventory() {
			copies.named[path.Base(file)] = append(copies.named[path.Base(file)], file)
		}
	}
	return copies.named
}

// pageWriters reads the scripts once for the whole project.
func (copies *Judge) pageWriters() []pageWriter {
	if copies.writers != nil {
		return copies.writers
	}
	copies.writers = []pageWriter{}
	for _, script := range copies.commandScripts() {
		if writer, ok := copies.pageWriterOf(script); ok {
			copies.writers = append(copies.writers, writer)
		}
	}
	return copies.writers
}

// commandScripts returns the scripts that a package.json script or a Makefile of the project runs.
func (copies *Judge) commandScripts() []string {
	scripts := []string{}
	seen := make(map[string]bool)
	for _, file := range copies.inventory() {
		commands := copies.commandsIn(file)
		for _, token := range commandScript.FindAllString(commands, -1) {
			script := copies.scriptAt(path.Dir(file), strings.TrimPrefix(token, "./"))
			if script != "" && !seen[script] && !testTooling.MatchString(script) {
				seen[script] = true
				scripts = append(scripts, script)
			}
		}
	}
	return scripts[:min(len(scripts), maxProducers)]
}

func (copies *Judge) commandsIn(file string) string {
	switch path.Base(file) {
	case "Makefile", "makefile":
		return copies.text(file)
	case "package.json":
		var manifest struct{ Scripts map[string]any }
		if !copies.readJSON(file, &manifest) {
			return ""
		}
		commands := []string{}
		for _, command := range manifest.Scripts {
			if written, ok := command.(string); ok {
				commands = append(commands, written)
			}
		}
		slices.Sort(commands)
		return strings.Join(commands, "\n")
	}
	return ""
}

// scriptAt resolves a path in a command. A recipe can change folder first, so a longer path that only one file below
// the folder ends with counts too.
func (copies *Judge) scriptAt(folder, token string) string {
	wanted := path.Join(folder, token)
	found := []string{}
	for _, file := range copies.filesByName()[path.Base(token)] {
		if file == wanted {
			return file
		}
		if strings.Contains(token, "/") && strings.HasSuffix(file, "/"+token) && (folder == "." || strings.HasPrefix(file, folder+"/")) {
			found = append(found, file)
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return ""
}

func (copies *Judge) pageWriterOf(script string) (pageWriter, bool) {
	text := copies.text(script)
	if len(text) > maxProducerBytes {
		return pageWriter{}, false
	}
	for _, module := range copies.importedModules(script, text) {
		if imported := copies.text(module); len(imported) <= maxProducerBytes {
			text += "\n" + imported
		}
	}
	if !writesFile.MatchString(text) || hasStartsPage(text) || !strings.Contains(strings.ToLower(text), ".htm") {
		return pageWriter{}, false
	}
	writer := pageWriter{named: make(map[string]bool)}
	for _, quoted := range quotedPath.FindAllStringSubmatch(text, -1) {
		writer.addPath(quoted[1])
	}
	writer.literals = extractHTMLTemplates(text)
	return writer, true
}

// extractHTMLTemplates starts at delimiters that open an HTML document so an odd
// delimiter in an earlier comment, string, or regex cannot shift literal pairing.
func extractHTMLTemplates(text string) []pageTemplate {
	templates := []pageTemplate{}
	for _, loc := range pageLiteral.FindAllStringIndex(text, -1) {
		delim := "`"
		if strings.HasPrefix(text[loc[0]:], `"""`) {
			delim = `"""`
		}
		start := loc[0] + len(delim)
		end := strings.Index(text[start:], delim)
		if end < 0 {
			continue
		}
		if template := readTemplate(text[start : start+end]); len(template.fixed) > 0 {
			templates = append(templates, template)
		}
	}
	return templates
}

// addPath reads a quoted path. The folders above the last one are no output folders.
func (writer *pageWriter) addPath(quoted string) {
	quoted = strings.TrimLeft(path.Clean(quoted), "./")
	folder, name := path.Split(quoted)
	writer.named[name] = true
	if folder != "" && isPage(name) {
		writer.pages = append(writer.pages, quoted)
	}
}

func hasStartsPage(text string) bool {
	if !startsPage.MatchString(text) {
		return false
	}
	stripped := idempotentWriteGuard.ReplaceAllStringFunc(text, func(match string) string {
		parts := idempotentWriteGuard.FindStringSubmatch(match)
		if parts != nil && strings.TrimSpace(parts[1]) == strings.TrimSpace(parts[2]) {
			return ""
		}
		return match
	})
	return startsPage.MatchString(stripped)
}

func (copies *Judge) importedModules(script, text string) []string {
	folder, candidates := path.Dir(script), []string{}
	if path.Ext(script) == ".py" {
		for _, module := range pythonImport.FindAllStringSubmatch(text, -1) {
			candidates = append(candidates, path.Join(folder, strings.ReplaceAll(module[1], ".", "/")+".py"))
		}
	} else {
		for _, module := range localImport.FindAllStringSubmatch(text, -1) {
			for _, extension := range []string{"", ".js", ".mjs", ".ts"} {
				candidates = append(candidates, path.Join(folder, module[1]+extension))
			}
		}
	}
	return slices.DeleteFunc(candidates, func(candidate string) bool {
		return !slices.Contains(copies.filesByName()[path.Base(candidate)], candidate)
	})
}
