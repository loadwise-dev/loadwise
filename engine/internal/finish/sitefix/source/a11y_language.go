package source

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	literalXmlLang = jsre.MustCompile(`^xml:lang\s*=\s*(?:(['"])([\s\S]*?)\1|([a-z0-9-]+)(?=[\s>]))`, "i")
	// The markup model omits some directives. Require ordinary literal attributes in the original opening tag.
	literalHtmlOpening = jsre.MustCompile(
		`^<html(?:[\t\n\f\r ]+(?!(?:v-|x-|ng-|data-ng-|data-x-|data-bind\b))(?:xml:lang|[a-z][a-z0-9_-]*)(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"[^"<>{}$]*"|'[^'<>{}$]*'|[^\t\n\f\r "'=<>`+"`"+`{}$]+))?)*[\t\n\f\r ]*>`,
		"i")
	literalLocale = jsre.MustCompile(`^lang[\t\n\f\r ]*=[\t\n\f\r ]*(['"]?)([a-z]{2,3}_(?:[a-z]{2}|\d{3}))\1(?=[\t\n\f\r >])`, "i")
)

type htmlLanguageTarget struct {
	html          *template.MarkupElement
	source        string
	openingOffset int
}

func findHtmlLanguageTarget(fileSystem vfs.FS, input sitefix.Input) (htmlLanguageTarget, bool) {
	file, _ := input.Finding.Get("file").(string)
	line, lineOK := input.Finding.Int("line")
	column, columnOK := input.Finding.Int("column")
	if file == "" || !lineOK || !columnOK || !htmlFile.Test(file) || input.File == nil {
		return htmlLanguageTarget{}, false
	}
	if isAngularTemplate(fileSystem, input.File.Absolute) {
		return htmlLanguageTarget{}, false
	}
	source := input.File.Text
	if template.ServerTemplateMarker.Test(source) {
		return htmlLanguageTarget{}, false
	}
	roots := template.TemplateDocument(file, source, template.DialectHTML, nil).Roots
	if len(roots) != 1 {
		return htmlLanguageTarget{}, false
	}
	html := roots[0]
	if html.TagName != "html" || html.Line != line || html.Column != column || html.HasSpreadAttributes {
		return htmlLanguageTarget{}, false
	}
	openingOffset, ok := offsetOf(source, line, column)
	if !ok || !literalHtmlOpening.Test(textFrom(source, openingOffset)) {
		return htmlLanguageTarget{}, false
	}
	return htmlLanguageTarget{html: html, source: source, openingOffset: openingOffset}, true
}

func attributesNamed(element *template.MarkupElement, name string) []*template.MarkupAttribute {
	var named []*template.MarkupAttribute
	for _, attribute := range element.Attributes {
		if attribute.Name == name {
			named = append(named, attribute)
		}
	}
	return named
}

// languageFix is html-language.ts languageFix.
func languageFix(fileSystem vfs.FS) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		target, ok := findHtmlLanguageTarget(fileSystem, input)
		if !ok || template.AttributeNamed(target.html, "lang") != nil {
			return nil
		}
		xmlLang := attributesNamed(target.html, "xml:lang")
		if len(xmlLang) != 1 || xmlLang[0].Value.Kind != template.MarkupValueStatic {
			return nil
		}
		attributeOffset, ok := offsetOf(target.source, xmlLang[0].Line, xmlLang[0].Column)
		if !ok {
			return nil
		}
		match := literalXmlLang.Exec(textFrom(target.source, attributeOffset))
		if match == nil {
			return nil
		}
		value, matched := match.Group(2)
		if !matched {
			value, matched = match.Group(3)
		}
		if !matched || value != xmlLang[0].Value.Text || !template.WellFormedLanguageTag(value) {
			return nil
		}
		quote, _ := match.Group(1)
		at := target.openingOffset + len("<html")
		return &sitefix.Result{
			Edits: []sitefix.Edit{{Start: at, End: at, NewText: " lang=" + quote + value + quote}},
			Note: "Verify the existing XML language declaration also names the primary language of this HTML " +
				"document.",
			RequiresReview: true,
		}
	}
}

// languageSeparatorFix is html-language.ts languageSeparatorFix.
func languageSeparatorFix(fileSystem vfs.FS) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		target, ok := findHtmlLanguageTarget(fileSystem, input)
		if !ok {
			return nil
		}
		lang := attributesNamed(target.html, "lang")
		if len(lang) != 1 || lang[0].Value.Kind != template.MarkupValueStatic ||
			template.AttributeNamed(target.html, "xml:lang") != nil {
			return nil
		}
		offset, ok := offsetOf(target.source, lang[0].Line, lang[0].Column)
		if !ok {
			return nil
		}
		match := literalLocale.Exec(textFrom(target.source, offset))
		if match == nil {
			return nil
		}
		locale, _ := match.Group(2)
		if locale != lang[0].Value.Text || !template.WellFormedLanguageTag(strings.Replace(locale, "_", "-", 1)) {
			return nil
		}
		at := offset + strings.IndexByte(match.Groups[0], '_')
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: at, End: at + 1, NewText: "-"}},
			Note:           "Verify the language and region describe the current page content.",
			RequiresReview: true,
		}
	}
}
