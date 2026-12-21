package markupscan

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func IsPerfMarkupFile(file string) bool {
	normalized := strings.ReplaceAll(file, "\\", "/")
	name := strings.ToLower(path.Base(normalized))
	switch extension := path.Ext(name); extension {
	case ".vue", ".svelte":
		// A file named just `.vue` has no extension in Node.
		if name != extension {
			return true
		}
	}
	return name == "index.html" || name == "app.html" && path.Base(path.Dir(normalized)) == "src"
}

func ScanPerfMarkup(file, text string) ([]*rule.Finding, *template.MarkupDocument) {
	extension := strings.ToLower(path.Ext(file))
	if extension == ".vue" {
		return frontendfrontend.ScanVueTracking(file, text)
	}
	var document *template.MarkupDocument
	findings := []*rule.Finding{}
	if extension == ".svelte" {
		var tags []template.SvelteTag
		document = template.TemplateDocument(file, text, template.DialectSvelte, &template.TemplateDocumentOptions{
			Observers: &template.TemplateObservers{SvelteTag: func(tag template.SvelteTag) { tags = append(tags, tag) }},
		})
		findings = SvelteEachFindings(document, tags)
	} else {
		document = template.TemplateDocument(file, text, template.DialectHTML, nil)
	}
	findings = append(findings, RenderBlockingScriptFindings(document)...)
	return coreautofocustemplate.WithReviewedReasons(text, findings), document
}
