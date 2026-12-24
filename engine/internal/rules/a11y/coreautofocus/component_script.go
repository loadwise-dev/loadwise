package coreautofocus

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

type componentScriptKey struct{}

// ComponentScript is the script a component keeps beside its template, such as `name.ts` for `name.html`; "" when
// the document has none. It is read once per document, and only when a finding asks.
func ComponentScript(context *RuleContext) string {
	document := context.Document
	return document.Memo(componentScriptKey{}, func() any {
		base, isTemplate := strings.CutSuffix(tspath.NormalizePath(document.File), ".html")
		if !isTemplate || context.FileSystem == nil || !tspath.IsRootedDiskPath(base) {
			return ""
		}
		source, err := system.ReadBoundedSource(context.FileSystem, base+".ts", "Component script")
		if err != nil {
			return ""
		}
		return source
	}).(string)
}

// methodBody is the text of the method or function a script declares under the name, up to the first closing brace
// indented like the declaration.
func methodBody(source, name string) string {
	header := regexp.MustCompile(`(?m)^([ \t]*)(?:(?:public|protected|private|async|function|export)\s+)*` +
		regexp.QuoteMeta(name) + `\s*(?::\s*(?:async\s*)?)?(?:function\s*)?\([^\n]*\{\s*$`).FindStringSubmatchIndex(source)
	if header == nil {
		return ""
	}
	body, _, _ := strings.Cut(source[header[0]:], "\n"+source[header[2]:header[3]]+"}")
	return body
}

type handlerBodyKey struct{ name string }

// handlerBody is what a named handler does, declared in the template's own file or in its component script. Several
// checks of one element ask for it, and each search reads the whole file.
func handlerBody(context *RuleContext, name string) string {
	if name == "" {
		return ""
	}
	return context.Document.Memo(handlerBodyKey{name}, func() any {
		if body := declaredBody(context.Document, name); body != "" {
			return body
		}
		if body := methodBody(context.Document.Text, name); body != "" {
			return body
		}
		return methodBody(ComponentScript(context), name)
	}).(string)
}

var namedHandler = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)(?:\(\s*(?:\$event)?\s*\))?$`)

// clickHandlerName is the function a click runs when the handler is only its name or a call passing the event on.
func clickHandlerName(element *template.MarkupElement, document *template.MarkupDocument) string {
	handler := strings.TrimSpace(handlerSource(document, template.AttributeNamed(element, "onclick")))
	if match := namedHandler.FindStringSubmatch(handler); match != nil {
		return match[1]
	}
	return ""
}
