package reviewcomment

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var markupFile = regexp.MustCompile(`(?i)\.(?:vue|svelte|astro|html?|html?\.(?:jinja2?|j2)|ejs|eta|handlebars|hbs|mustache|njk|nunjucks)$`)

// IsMarkupFile reports whether the file's checks honour a `<!-- -->` review comment.
func IsMarkupFile(file string) bool { return markupFile.MatchString(file) }

// InMarkup lists a template's `<!-- -->` comments that start with the marker, malformed ones included. A comment covers
// its own line, and the line below when it starts its line.
func InMarkup(text string) []Comment {
	var comments []Comment
	line, counted := 1, 0
	for from := 0; ; {
		found := strings.Index(text[from:], Marker)
		if found < 0 {
			return comments
		}
		marker := from + found
		from = marker + len(Marker)
		before := strings.TrimRight(text[:marker], "\t\r\n ")
		if !strings.HasSuffix(before, "<!--") {
			continue
		}
		length := strings.Index(text[marker:], "-->")
		if length < 0 {
			return comments
		}
		line += strings.Count(text[counted:marker], "\n")
		counted = marker
		comment := Comment{Place: Markup, Line: line, Words: strings.TrimSpace(text[marker : marker+length])}
		if !strings.Contains(text[len(before):marker+length], "\n") {
			comment.readDirective(" " + comment.Words)
			comment.own = line
			// Another comment may stand between the start of the line and this one.
			if start := strings.LastIndex(before, "\n") + 1; strings.HasPrefix(strings.TrimSpace(before[start:]), "<!--") {
				comment.next = line + 1
			}
		}
		comments = append(comments, comment)
	}
}

// InMarkupFile lists the review comments of a whole template file: those of the template, and the `//` ones in the
// scripts of a Vue or Svelte component. Malformed ones are included.
func InMarkupFile(file, text string) []Comment {
	comments := InMarkup(text)
	script := componentScript(file, text)
	if script == nil || !strings.Contains(script.Text, Marker) {
		return comments
	}
	kind := core.ScriptKindTS
	if script.Extension == ".tsx" {
		kind = core.ScriptKindTSX
	}
	options := ast.SourceFileParseOptions{FileName: "/component" + script.Extension, Path: tspath.Path("/component" + script.Extension)}
	return append(comments, In(parser.ParseSourceFile(options, script.Text, kind))...)
}

// ScriptLines tells which 1-based lines of a Vue or Svelte component hold script code, where `//` comments work.
func ScriptLines(file, text string) func(line int) bool {
	script := componentScript(file, text)
	if script == nil {
		return func(int) bool { return false }
	}
	lines := strings.Split(script.Text, "\n")
	return func(line int) bool { return line > 0 && line <= len(lines) && strings.TrimSpace(lines[line-1]) != "" }
}

// componentScript is the component's scripts with everything else blanked, so lines stay; nil when it has none.
func componentScript(file, text string) *sharedmisc.ExtractedScript {
	if !sharedmisc.IsComponentFile(file) {
		return nil
	}
	script, err := sharedmisc.ExtractComponentScript(file, text)
	if err != nil { // The scan reports a component whose scripts it cannot locate and skips it.
		return nil
	}
	return script
}
