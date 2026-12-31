package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A small and exact stylesheet reader: the rules of a page or component, and whether one of them takes an element off
// the screen until a script or a state adds something the markup does not hold.

const maxPageStylesheets = 8

// A markup comment is matched too, so that a style block written inside one is passed over.
var styleBlock = regexp.MustCompile(`(?is)<!--.*?-->|<style\b([^>]*)>(.*?)</style\s*>`)
var mediaAttribute = regexp.MustCompile(`(?i)\smedia\s*=\s*["']?\s*([^"'>]*)`)

// Comments and strings may hold braces that open or close nothing.
var styleNoise = regexp.MustCompile(`(?s)/\*.*?\*/|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'`)

// A class by which a stylesheet that was not read commonly displays an element.
var displayingClass = regexp.MustCompile(`^(?:d-(?:\w+-)?(?:block|flex|grid|inline[\w-]*)|block|flex|grid|show|shown|open|opened|active|visible|is-active|is-open|in)$`)
var hidingDeclaration = regexp.MustCompile(`(?i)(?:^|;)\s*(?:display\s*:\s*none|visibility\s*:\s*hidden)\s*(?:!important\s*)?(?:;|$)`)

// Any display value but `none` shows the element.
var showingDeclaration = regexp.MustCompile(`(?i)(?:^|;)\s*(?:display\s*:\s*(?:[^n\s;]|n[^o])|visibility\s*:\s*visible)`)
var lastCompound = regexp.MustCompile(`[^\s>+~]+$`)
var selectorPart = regexp.MustCompile(`[.#][\w-]+|\[|::?[\w-]+`)

type styleRule struct {
	selectors   []string
	body        string
	conditional bool
}

// displayRule is a rule that hides or shows what it selects. It is read once, because every element of a page is
// compared with every such rule.
type displayRule struct {
	selectors    []string
	subjects     [][]string
	hides, shows bool
	conditional  bool
}

type displayRulesKey struct{}

func displayRules(context *RuleContext) []displayRule {
	return context.Document.Memo(displayRulesKey{}, func() any {
		var rules []displayRule
		for _, styles := range pageStyles(context) {
			read := displayRule{hides: hidingDeclaration.MatchString(styles.body), shows: showingDeclaration.MatchString(styles.body), conditional: styles.conditional}
			if !read.hides && !read.shows {
				continue
			}
			for _, selector := range styles.selectors {
				selector = strings.TrimSpace(selector)
				read.selectors = append(read.selectors, selector)
				read.subjects = append(read.subjects, selectorPart.FindAllString(lastCompound.FindString(selector), -1))
			}
			rules = append(rules, read)
		}
		return rules
	}).([]displayRule)
}

type pageStylesKey struct{}

// pageStyles is the rules of the document's own style blocks and, for a plain page, of the local stylesheets it links.
func pageStyles(context *RuleContext) []styleRule {
	document := context.Document
	return document.Memo(pageStylesKey{}, func() any {
		var rules []styleRule
		for _, block := range styleBlock.FindAllStringSubmatch(document.Text, -1) {
			if media := mediaAttribute.FindStringSubmatch(block[1]); media == nil || appliesOnScreen(media[1]) {
				rules = appendStyleRules(rules, block[2])
			}
		}
		for _, stylesheet := range linkedStylesheets(context) {
			rules = appendStyleRules(rules, stylesheet)
		}
		return rules
	}).([]styleRule)
}

// appliesOnScreen is false for a print sheet and for one that waits for a media query.
func appliesOnScreen(media string) bool {
	switch strings.ToLower(strings.TrimSpace(media)) {
	case "", "all", "screen":
		return true
	}
	return false
}

// localStylesheet is the address of a stylesheet of this project that the screen uses, "" for any other element.
func localStylesheet(element *template.MarkupElement) string {
	address, written := template.StaticAttributeText(element, "href")
	address, _, _ = strings.Cut(address, "?")
	media, _ := template.StaticAttributeText(element, "media")
	relation, _ := template.StaticAttributeText(element, "rel")
	if element.TagName != "link" || !written || !appliesOnScreen(media) || strings.Contains(strings.ToLower(relation), "alternate") ||
		!strings.HasSuffix(address, ".css") || strings.HasSuffix(address, ".min.css") || strings.Contains(address, "//") {
		return ""
	}
	return address
}

func linkedStylesheets(context *RuleContext) []string {
	document := context.Document
	if context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
		return nil
	}
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(document.File))
	var sources []string
	for _, element := range template.WalkElements(document.Roots) {
		address := localStylesheet(element)
		if address == "" || len(sources) == maxPageStylesheets {
			continue
		}
		path := tspath.CombinePaths(directory, strings.TrimPrefix(address, "/"))
		if source, err := system.ReadBoundedSource(context.FileSystem, path, "Page stylesheet"); err == nil {
			sources = append(sources, source)
		}
	}
	return sources
}

// appendStyleRules reads the rules of one stylesheet. A rule inside another block is conditional: an at-rule asks for a
// medium or a feature, and a nested rule for an outer element.
func appendStyleRules(rules []styleRule, source string) []styleRule {
	source = styleNoise.ReplaceAllString(source, " ")
	var atRules []bool
	start := 0
	selector := ""
	for index := 0; index < len(source); index++ {
		switch source[index] {
		case '{':
			header := strings.TrimSpace(source[start:index])
			if cut := strings.LastIndexByte(header, ';'); cut >= 0 {
				header = strings.TrimSpace(header[cut+1:])
			}
			atRules = append(atRules, strings.HasPrefix(header, "@"))
			selector, start = header, index+1
		case '}':
			if len(atRules) == 0 {
				start = index + 1
				continue
			}
			if !atRules[len(atRules)-1] && selector != "" {
				rules = append(rules, styleRule{selectors: strings.Split(selector, ","), body: source[start:index],
					conditional: len(atRules) > 1})
			}
			atRules, selector, start = atRules[:len(atRules)-1], "", index+1
		}
	}
	return rules
}

// hiddenByPageStylesheet is true when a rule for exactly one class or the id of the element hides it at every width,
// and no rule shows it without asking for a further class, attribute or state.
func hiddenByPageStylesheet(element *template.MarkupElement, context *RuleContext) bool {
	if template.HasAttribute(element, "style") || hasDisplayingClass(element) {
		return false
	}
	names := staticSelectorNames(element)
	if len(names) == 0 {
		return false
	}
	hidden := false
	for _, rule := range displayRules(context) {
		if rule.hides && !rule.conditional && slices.ContainsFunc(rule.selectors, func(selector string) bool { return slices.Contains(names, selector) }) {
			hidden = true
		}
		// `display: flex; visibility: hidden` hides all the same.
		if rule.shows && !rule.hides && rule.appliesAsWritten(names) {
			return false
		}
	}
	return hidden
}

func hasDisplayingClass(element *template.MarkupElement) bool {
	class, _ := template.StaticAttributeText(element, "class")
	return responsiveDisplay.MatchString(class) || slices.ContainsFunc(strings.Fields(class), displayingClass.MatchString)
}

func staticSelectorNames(element *template.MarkupElement) []string {
	var names []string
	if class, written := template.StaticAttributeText(element, "class"); written {
		for _, name := range strings.Fields(class) {
			names = append(names, "."+name)
		}
	}
	if id, written := template.StaticAttributeText(element, "id"); written && id != "" {
		names = append(names, "#"+id)
	}
	return names
}

// appliesAsWritten is true when a selector's subject names the element and asks for nothing it does not hold.
func (rule displayRule) appliesAsWritten(names []string) bool {
	return slices.ContainsFunc(rule.subjects, func(parts []string) bool {
		return len(parts) > 0 && !slices.ContainsFunc(parts, func(part string) bool { return !slices.Contains(names, part) })
	})
}
