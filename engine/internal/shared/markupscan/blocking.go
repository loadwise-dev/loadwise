// Port of lib/performance/frontend/html-render-blocking.ts.
package markupscan

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var classicScriptTypes = jskit.NewSet(
	"application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
	"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
	"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
	"text/x-ecmascript", "text/x-javascript",
)
var headContentTags = jskit.NewSet("base", "link", "meta", "noscript", "script", "style", "template", "title")
var scriptOnlyDocument = jsre.MustCompile(`^\s*<!doctype\s+html>\s*<html>\s*<head>\s*<script\s[^>]*>\s*</script>\s*</head>\s*</html>\s*$`, "i")
var playgroundTitle = jsre.MustCompile(`\bplayground\b`, "i")
var playgroundSource = jsre.MustCompile(`^(?:\./)?playground/`, "i")
var omittedURL = jsre.MustCompile(`^\s*=\s*(["']?)\{\s*(?:null|undefined|""|''|\x60\x60)\s*\}\1(?=[\s/>]|$)`, "")
var omittedFlag = jsre.MustCompile(`^\s*=\s*(["']?)\{\s*false\s*\}\1(?=[\s/>]|$)`, "")

type scriptScan struct {
	document   *template.MarkupDocument
	starts     []int
	scriptOnly bool
	playground bool
	findings   []*rule.Finding
}

func (scan *scriptScan) omitted(attribute *template.MarkupAttribute) bool {
	if scan.starts == nil || attribute.Value.Kind != template.MarkupValueDynamic {
		return false
	}
	// Inspect the raw expression because the parser marked its normalized value dynamic.
	start := scan.starts[attribute.Line-1]
	line := scan.document.Text[start:]
	value := line[tsx.ByteOffset(line, attribute.Column-1)+len(attribute.Name):]
	if attribute.Name == "src" {
		return omittedURL.Test(value)
	}
	return omittedFlag.Test(value)
}

func (scan *scriptScan) blocking(element *template.MarkupElement) bool {
	if element.TagName != "script" || element.HasSpreadAttributes {
		return false
	}
	source := template.AttributeNamed(element, "src")
	if source == nil || scan.omitted(source) || (source.Value.Kind == template.MarkupValueStatic && jskit.Trim(source.Value.Text) == "") {
		return false
	}
	for _, flag := range []string{"async", "defer", "nomodule"} {
		if attribute := template.AttributeNamed(element, flag); attribute != nil && !scan.omitted(attribute) {
			return false
		}
	}
	scriptType := template.AttributeNamed(element, "type")
	prefix := ""
	if scriptType == nil {
		scriptType = template.AttributeNamed(element, "language")
		prefix = "text/"
	}
	if scriptType == nil {
		return true
	}
	if scriptType.Value.Kind != template.MarkupValueStatic {
		return false
	}
	mime := strings.Trim(prefix+scriptType.Value.Text, "\t\n\f\r ")
	return scriptType.Value.Text == "" || classicScriptTypes.Has(jskit.ToLowerCase(mime))
}

func hasPlaygroundTitle(elements []*template.MarkupElement) bool {
	for _, tag := range []string{"html", "head", "title"} {
		var found *template.MarkupElement
		for _, element := range elements {
			if element.TagName == tag {
				found = element
				break
			}
		}
		if found == nil {
			return false
		}
		if tag == "title" {
			return found.StaticText != nil && playgroundTitle.Test(*found.StaticText)
		}
		elements = found.Children
	}
	return false
}
func (scan *scriptScan) reason(script *template.MarkupElement) any {
	if scan.scriptOnly {
		return "This document contains only a script and has no visible page content waiting to render."
	}
	if scan.playground {
		source := template.AttributeNamed(script, "src")
		if source.Value.Kind == template.MarkupValueStatic && playgroundSource.Test(source.Value.Text) {
			return "This page loads a local playground script. Check whether the playground is deployed publicly."
		}
	}
	return rule.Undefined
}

const blockingMessage = "This `<script src>` in the document head has no `async`, `defer` or `type=\"module\"`, so the browser stops parsing the page and paints nothing until the script has downloaded and run, on every page load. Add `defer` (keeps execution order) or `async`, or load it as a module."

func (scan *scriptScan) visit(elements []*template.MarkupElement, inHead, inHTMLHead bool) {
	for _, element := range elements {
		tag := element.TagName
		// Non-metadata content implicitly closes an HTML head.
		if inHTMLHead && !headContentTags.Has(tag) {
			return
		}
		switch tag {
		case "body", "noscript", "template":
			continue
		}
		if inHead && scan.blocking(element) {
			finding := rule.EmptyFinding().Set("contextualReason", scan.reason(element)).Set("file", scan.document.File).
				Set("line", element.Line).Set("column", element.Column).Set("ruleId", "frontend-render-blocking-script").Set("message", blockingMessage)
			scan.findings = append(scan.findings, finding)
		}
		scan.visit(element.Children, inHead || tag == "head" || tag == "svelte:head", tag == "head")
	}
}

func RenderBlockingScriptFindings(document *template.MarkupDocument) []*rule.Finding {
	scan := scriptScan{document: document, scriptOnly: scriptOnlyDocument.Test(document.Text), playground: hasPlaygroundTitle(document.Roots), findings: []*rule.Finding{}}
	if strings.HasSuffix(jskit.ToLowerCase(document.File), ".svelte") {
		scan.starts = template.LineStartOffsets(document.Text)
	}
	scan.visit(document.Roots, false, false)
	return scan.findings
}
