package sharedmisc

import (
	"path"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var (
	importerFile = jsre.MustCompile(`\.(?:vue|svelte|astro)$`, "i")
	// The frontmatter of an Astro component is the code between its leading `---` lines.
	astroFrontmatter = jsre.MustCompile(`^\uFEFF?\s*---[ \t]*\r?\n([\s\S]*?)\r?\n---`, "")
)

// ImporterScript is the code of a component file, read only for what it imports.
type ImporterScript struct {
	Text string
	TSX  bool
}

// IsImporterFile reports whether the file is a component that can import project modules.
func IsImporterFile(filename string) bool {
	return importerFile.Test(filename)
}

// ExtractImporterScript is the script blocks and Astro frontmatter of a component, everything else blanked so lines
// stay, followed by an import of each file a `<script src>` names. The error means the blocks could not be located.
func ExtractImporterScript(filename string, text string) (ImporterScript, error) {
	ranges := []scriptBlock{}
	markup := text
	dialect := template.DialectVue
	switch strings.ToLower(path.Ext(filename)) {
	case ".svelte":
		dialect = template.DialectSvelte
	case ".astro":
		if match := astroFrontmatter.Exec(text); match != nil {
			body, _ := match.Group(1)
			start := strings.Index(text, body)
			ranges = append(ranges, scriptBlock{start: start, end: start + len(body)})
			// The frontmatter is code, so the markup parser must not read it.
			markup = text[:start] + blankScriptText(body) + text[start+len(body):]
		}
	}
	scripts, err := parseTemplateScripts(filename, markup, dialect)
	if err != nil {
		return ImporterScript{}, err
	}
	// Blanking is per UTF-16 unit, so a frontmatter outside ASCII moves the markup's byte offsets.
	shift := len(text) - len(markup)
	script := ImporterScript{}
	sources := []string{}
	for _, found := range scripts {
		if source := markupAttributeNamed(found.attributes, "src"); source != nil {
			sources = append(sources, scriptSourceSpecifier(source))
			continue
		}
		if language, live := scriptLanguage(found.attributes); live {
			script.TSX = script.TSX || jsxLanguages.Has(language)
			ranges = append(ranges, scriptBlock{start: found.start + shift, end: found.end + shift})
		}
	}
	var code strings.Builder
	cursor := 0
	for _, block := range ranges {
		code.WriteString(blankScriptText(sliceBytes(text, cursor, block.start)))
		code.WriteString(sliceBytes(text, block.start, block.end))
		code.WriteString("\n;")
		cursor = max(cursor, block.end)
	}
	for index, source := range sources {
		if source != "" {
			code.WriteString("\nimport * as loadwiseSource" + strconv.Itoa(index) + " from " + strconv.Quote(source) + ";")
		}
	}
	code.WriteString(moduleMarker)
	script.Text = code.String()
	return script, nil
}

// scriptSourceSpecifier is the import a static `src` stands for; empty for a remote, root-absolute or dynamic one.
func scriptSourceSpecifier(attribute *template.MarkupAttribute) string {
	if attribute.Value.Kind != template.MarkupValueStatic {
		return ""
	}
	source := strings.TrimSpace(attribute.Value.Text)
	switch {
	case source == "" || strings.HasPrefix(source, "/") || strings.Contains(source, ":"):
		return ""
	case strings.ContainsAny(source[:1], ".@~#$"):
		return source
	}
	return "./" + source
}
