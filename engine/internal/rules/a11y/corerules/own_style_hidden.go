package corerules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const ownStyleHiddenReason = "The component's own stylesheet keeps this file picker off the page and a script opens it, so nobody meets the input itself. Check that the visible trigger has an accessible name."

var bracedStylesheet = regexp.MustCompile(`\.(?:css|scss|less)$`)
var styleAddresses = regexp.MustCompile(`\bstyleUrls?\s*:\s*(\[[^\]]*\]|['"\x60][^'"\x60]*['"\x60])`)
var quotedText = regexp.MustCompile(`['"\x60]([^'"\x60]*)['"\x60]`)
var inlineStyles = regexp.MustCompile(`\bstyles\s*:`)
var moduleAttribute = regexp.MustCompile(`(?:^|\s)module(?:\s|=|$)`)
var sourceAttribute = regexp.MustCompile(`(?:^|\s)src\s*=`)

var scopedByDefault = regexp.MustCompile(`\.(?:svelte|astro)$`)
var scopedAttribute = regexp.MustCompile(`(?:^|\s)scoped(?:\s|=|$)`)
var lineComment = regexp.MustCompile(`(?m)(^|[\s;{}])//[^\n]*`)
var styleInterpolation = regexp.MustCompile(`[#@]\{[^{}]*\}`)
var shownDeclaration = regexp.MustCompile(`(?i)^(?:display\s*:\s*(?:[^n\s]|n[^o])|visibility\s*:\s*visible|all\s*:|@(?:apply|include|extend)\b)`)
var goneDeclaration = regexp.MustCompile(`(?i)^(?:display\s*:\s*none|visibility\s*:\s*hidden)\s*(?:!important)?$`)
var leadingTag = regexp.MustCompile(`^[\w-]+`)
var classOrID = regexp.MustCompile(`[.#][\w-]+`)

// What a script writes to put an element on the screen again.
var scriptShows = regexp.MustCompile(`\.style\s*(?:=[^=]|\.(?:display|visibility|setProperty)|\[)|cssText|\.classList\b|\.className\s*=[^=]|\.(?:addClass|removeClass|toggleClass|setStyle|css)\(|\.show\(|(?:Attribute|Attr|attr)\(\s*['"](?:style|class)`)

type styleDeclaration struct {
	selectors   []string
	text        string
	conditional bool
}

// hiddenByOwnStylesheet is true for a file input that script clicks, when a plain rule of the component's own styles for
// its class or id takes it off the page at every width, and no rule or script of the component puts it back.
func hiddenByOwnStylesheet(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "input" || !template.IsStaticValue(element, "type", "file") || element.HasSpreadAttributes ||
		bindsClassOrStyle(element) || template.HasAttribute(element, "style") {
		return false
	}
	names := staticSelectorNames(element)
	if len(names) == 0 || !plainRuleHides(element, names, ownStyleDeclarations(context)) {
		return false
	}
	class := componentClass(context)
	return clickedByScript(element, context.Document, context.Document.Text+"\n"+class) &&
		!scriptShows.MatchString(context.Document.Text) && !scriptShows.MatchString(class)
}

// plainRuleHides is false as soon as a rule that shows something may mean this element, or names its class or id at all.
func plainRuleHides(element *template.MarkupElement, names []string, declarations []styleDeclaration) bool {
	hidden := false
	for _, declaration := range declarations {
		shows := shownDeclaration.MatchString(declaration.text)
		for _, selector := range declaration.selectors {
			if shows && mayMatch(selector, element, names) {
				return false
			}
			if !declaration.conditional && goneDeclaration.MatchString(declaration.text) && isPlainSelector(selector, element, names) {
				hidden = true
			}
		}
	}
	return hidden
}

func bindsClassOrStyle(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := strings.ToLower(attribute.Name)
		bound := strings.Contains(name, "class") || strings.Contains(name, "style")
		return bound && (attribute.Value.Kind == template.MarkupValueDynamic || name != "class" && name != "classname")
	})
}

// isPlainSelector is one compound of the element's class or id, with or without its tag.
func isPlainSelector(selector string, element *template.MarkupElement, names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		return selector == name || selector == element.TagName+name
	})
}

// mayMatch: the selector names a class or id of the element anywhere, or its subject asks for none and names the
// element's tag or no tag.
func mayMatch(selector string, element *template.MarkupElement, names []string) bool {
	if slices.ContainsFunc(classOrID.FindAllString(selector, -1), func(part string) bool { return slices.Contains(names, part) }) {
		return true
	}
	subject := lastCompound.FindString(strings.TrimRight(selector, ") "))
	tag := leadingTag.FindString(subject)
	return !classOrID.MatchString(subject) && (tag == "" || strings.EqualFold(tag, element.TagName))
}

type ownStylesKey struct{}

func ownStyleDeclarations(context *RuleContext) []styleDeclaration {
	return context.Document.Memo(ownStylesKey{}, func() any {
		var declarations []styleDeclaration
		for _, source := range ownStylesheets(context) {
			declarations = appendDeclarations(declarations, source)
		}
		return declarations
	}).([]styleDeclaration)
}

// ownStylesheets are the style blocks of a single file component, or the stylesheets an Angular component names.
func ownStylesheets(context *RuleContext) []string {
	document := context.Document
	var sources []string
	vue := strings.HasSuffix(document.File, ".vue")
	if vue || scopedByDefault.MatchString(document.File) {
		blocks := styleBlock.FindAllStringSubmatch(document.Text, -1)
		// A Vue file without a scoped block leaves the class to the styles of the whole application.
		if vue && !slices.ContainsFunc(blocks, func(block []string) bool { return scopedAttribute.MatchString(block[1]) }) {
			return nil
		}
		for _, block := range blocks {
			if sourceAttribute.MatchString(block[1]) {
				return nil
			}
			if media := mediaAttribute.FindStringSubmatch(block[1]); media != nil && !appliesOnScreen(media[1]) {
				continue
			}
			// A module block renames its classes, so it says nothing about the written ones.
			if !moduleAttribute.MatchString(block[1]) {
				sources = append(sources, block[2])
			}
		}
		return sources
	}
	return componentStylesheets(context)
}

// componentStylesheets are all the stylesheets an Angular component names, or none when one of them cannot be read.
func componentStylesheets(context *RuleContext) []string {
	class := withoutComments(componentClass(context))
	named := styleAddresses.FindAllStringSubmatch(class, -1)
	if len(named) != 1 || inlineStyles.MatchString(class) {
		return nil
	}
	directory := tspath.GetDirectoryPath(tspath.NormalizeSlashes(context.Document.File))
	var sources []string
	for _, address := range quotedText.FindAllStringSubmatch(named[0][1], -1) {
		text, read := context.FileSystem.ReadFile(tspath.CombinePaths(directory, address[1]))
		if !read || !bracedStylesheet.MatchString(address[1]) {
			return nil
		}
		sources = append(sources, text)
	}
	return sources
}

// appendDeclarations reads a possibly nested stylesheet and gives every declaration its full selectors.
func appendDeclarations(declarations []styleDeclaration, source string) []styleDeclaration {
	source = styleNoise.ReplaceAllString(source, " ")
	source = styleInterpolation.ReplaceAllString(lineComment.ReplaceAllString(source, "$1"), "x")
	stack := []styleDeclaration{{}}
	start := 0
	for index := 0; index < len(source); index++ {
		character := source[index]
		if character != '{' && character != '}' && character != ';' {
			continue
		}
		written := strings.TrimSpace(source[start:index])
		start = index + 1
		current := stack[len(stack)-1]
		switch {
		case character == '{':
			stack = append(stack, nestedBlock(current, written))
			continue
		case written != "":
			current.text = written
			declarations = append(declarations, current)
		}
		if character == '}' && len(stack) > 1 {
			stack = stack[:len(stack)-1]
		}
	}
	return declarations
}

// nestedBlock joins a header to its parent. An at-rule keeps the parent's selectors and makes them conditional.
func nestedBlock(parent styleDeclaration, header string) styleDeclaration {
	if strings.HasPrefix(header, "@") {
		return styleDeclaration{selectors: parent.selectors, conditional: true}
	}
	block := styleDeclaration{conditional: parent.conditional}
	for _, selector := range strings.Split(header, ",") {
		selector = strings.TrimSpace(selector)
		if len(parent.selectors) == 0 {
			block.selectors = append(block.selectors, selector)
		}
		for _, outer := range parent.selectors {
			if strings.Contains(selector, "&") {
				block.selectors = append(block.selectors, strings.ReplaceAll(selector, "&", outer))
			} else {
				block.selectors = append(block.selectors, outer+" "+selector)
			}
		}
	}
	return block
}
