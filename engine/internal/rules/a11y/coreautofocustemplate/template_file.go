// The accessibility findings of one markup file outside the TypeScript program: .html, .vue or .svelte.
package coreautofocustemplate

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const unitID = "R-a11y-core-autofocus-template"

// A long line of markup can indicate bundler output. Ignore quoted
// attribute values such as embedded images and SVG path data.
const minifiedLineLength = 5000
const generatedHeaderLength = 2048
const maxSiblingScriptCount = 50

// The marker must sit inside one comment: a lazy `[\s\S]*?` would run past a `-->` and let a hand-written page whose
// text says "do not edit" count as generated.
var generatedCommentPattern = jsre.MustCompile(`<!--(?!-?>)(?:(?!-->)[\s\S])*?(?:@generated|auto-?generated|generated (?:by|automatically|from)|do not (?:edit|modify))(?:(?!-->)[\s\S])*?-->`, "i")
var generatorMetaPattern = jsre.MustCompile(`<meta\s+name\s*=\s*["']generator["']`, "i")
var minifiedMarkupPattern = jsre.MustCompile(`[.-]min\.html?(?:\.(?:jinja|jinja2|j2))?$`, "i")
var angularComponentTemplatePattern = jsre.MustCompile(`\.component\.html?$`, "i")
var openingTagStartPattern = jsre.MustCompile(`^<([A-Za-z][\w-]*)`, "")
var reviewCommentPattern = jsre.MustCompile(`<!--\s*loadwise-reviewed\s+([a-z][a-z0-9-]*)\s+--\s+(\S.*?)(?<!\s)\s*-->`, "")

// Patterns that langAttribute, hasRawHtmlToken and the review lines compile once.
var langAttributePattern = jsre.MustCompile(`([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`+"`"+`]+)))?`, "g")
var rawHtmlTokenPattern = jsre.MustCompile(`\{\s*@html\b`, "")
var lineBreakPattern = jsre.MustCompile(`\r?\n`, "")

// VueTemplateOptions is the TS `options?: boolean | TemplateObservers` parameter of readVueTemplate: a boolean sets
// ReportMalformed, an object sets Observers.
type VueTemplateOptions struct {
	ReportMalformed bool
	Observers       *template.TemplateObservers
}

// ComponentBindings is the result object of readComponentBindings. SkipReason is "" when the TS leaves it undefined.
type ComponentBindings struct {
	Bindings   []template.RawHtmlBinding
	Scripts    []string
	SkipReason string
}

var quotedMarkupAttribute = regexp.MustCompile(`((?:^|[ \t])[\w:.-]+[ \t]*=[ \t]*)(?:"[^"]*"|'[^']*')`)

const quotedScriptAttributes = `(?:[ \t]+[\w:.-]+[ \t]*=[ \t]*(?:"[^"<>]*"|'[^'<>]*'))*`

var jsonScriptOpening = regexp.MustCompile(`(?i)^<script` + quotedScriptAttributes +
	`[ \t]+type[ \t]*=[ \t]*(?:"application/json"|'application/json')` + quotedScriptAttributes + `[ \t]*$`)

// A serialized state block can be much longer than the surrounding HTML.
// Require a whole line and no interior '<' so we never ignore markup after an early closer.
func isJSONScriptLine(line string) bool {
	const closing = "</script>"
	line = strings.TrimSpace(line)
	if len(line) < len(closing) || !strings.EqualFold(line[len(line)-len(closing):], closing) {
		return false
	}
	opening, body, found := strings.Cut(line[:len(line)-len(closing)], ">")
	return found && len(opening) < minifiedLineLength && jsonScriptOpening.MatchString(opening) && !strings.Contains(body, "<")
}

func hasMinifiedLine(text string) bool {
	lineStart := 0
	for lineStart < len(text) {
		newline := strings.IndexByte(text[lineStart:], '\n')
		lineEnd := len(text)
		if newline != -1 {
			lineEnd = lineStart + newline
		}
		// A line of at most minifiedLineLength bytes has at most that many UTF-16 units.
		if lineEnd-lineStart > minifiedLineLength && !isJSONScriptLine(text[lineStart:lineEnd]) {
			markup := quotedMarkupAttribute.ReplaceAllString(text[lineStart:lineEnd], "$1")
			if len(markup) > minifiedLineLength && jskit.Length(markup) > minifiedLineLength {
				return true
			}
		}
		lineStart = lineEnd + 1
	}
	return false
}

func isSkippedMarkup(file string, text string) bool {
	if sharedmisc.IsVendoredMinified(file) || minifiedMarkupPattern.Test(file) {
		return true
	}
	header := jskit.Slice(text, 0, generatedHeaderLength)
	return generatedCommentPattern.Test(header) || generatorMetaPattern.Test(header)
}

type siblingTemplates struct {
	stylesByTemplate *jskit.Map[string, bool]
	incomplete       bool
}

// The TS keeps the sibling scripts of a folder in an AsyncLocalStorage cache (withTemplateUrlCache) so that a folder of
// many pages reads every script once. The cache only saves reads: every call here reads the folder again and finds the
// same result.
func siblingTemplateUrls(fileSystem vfs.FS, directory string) siblingTemplates {
	stylesByTemplate := jskit.NewMap[string, bool]()
	if !fileSystem.DirectoryExists(directory) {
		return siblingTemplates{stylesByTemplate: stylesByTemplate, incomplete: true}
	}
	entries := fileSystem.GetAccessibleEntries(directory)
	names := append(append([]string{}, entries.Files...), entries.Directories...)
	jskit.SortStrings(names)
	var scripts []string
	for _, name := range names {
		if strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".d.ts") {
			scripts = append(scripts, name)
		}
	}
	incomplete := len(scripts) > maxSiblingScriptCount
	for index, name := range scripts {
		if index >= maxSiblingScriptCount {
			break
		}
		script := tspath.CombinePaths(directory, name)
		source, err := system.ReadBoundedSource(fileSystem, script, "Angular component")
		if err != nil {
			// A missing or oversized script must not prevent discovery in the remaining siblings.
			incomplete = true
			continue
		}
		// The TS passes the bare name: it only picks the script kind. The Go parser insists on an absolute path.
		template.CollectTemplateUrls(script, source, stylesByTemplate)
	}
	return siblingTemplates{stylesByTemplate: stylesByTemplate, incomplete: incomplete}
}

// extname is path.extname: the text from the last dot of the base name, "" for a dotfile or a trailing dot.
func extname(file string) string {
	base := tspath.GetBaseFileName(file)
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot == len(base)-1 {
		return ""
	}
	return base[dot:]
}

// isAngularTemplate is true for a template an Angular component loads: named `*.component.html` or named by a sibling
// script's templateUrl.
func isAngularTemplate(fileSystem vfs.FS, file string) bool {
	if angularComponentTemplatePattern.Test(file) {
		return true
	}
	resolved := system.AbsolutePath(fileSystem, file)
	return siblingTemplateUrls(fileSystem, tspath.GetDirectoryPath(resolved)).stylesByTemplate.Has(tspath.GetBaseFileName(resolved))
}

// OpeningTagEnd returns the offset just after the `>` ending the tag opened at `tagStart`, skipping quoted attribute
// values; -1 if unterminated.
func OpeningTagEnd(text string, tagStart int) int {
	var quote byte
	for index := tagStart; index < len(text); index++ {
		character := text[index]
		if quote != 0 {
			if character == quote {
				quote = 0
			}
		} else if character == '"' || character == '\'' {
			quote = character
		} else if character == '>' {
			return index + 1
		}
	}
	return -1
}

// openingTagEnds holds OpeningTagEnd for every offset of the text, worked out from the end in one pass.
func openingTagEnds(text string) []int {
	ends := make([]int, len(text)+1)
	ends[len(text)] = -1
	// nextQuote is the offset of the next double and single quote after the one being read.
	nextQuote := map[byte]int{}
	for index := len(text) - 1; index >= 0; index-- {
		switch character := text[index]; character {
		case '>':
			ends[index] = index + 1
		case '"', '\'':
			ends[index] = -1
			if closing, found := nextQuote[character]; found {
				ends[index] = ends[closing+1]
			}
			nextQuote[character] = index
		default:
			ends[index] = ends[index+1]
		}
	}
	return ends
}

func skipBlock(input *jsre.Input, name string, from int) int {
	closing := jsre.MustCompile("</"+name+`\s*>`, "ig")
	match := closing.ExecInput(input, from)
	if match == nil {
		return -1
	}
	return match.End()
}

// UnsupportedVuePreprocessorError is the error the TS class of that name throws; it travels as a panic value.
type UnsupportedVuePreprocessorError struct {
	Message string
}

func newUnsupportedVuePreprocessorError(language string) *UnsupportedVuePreprocessorError {
	return &UnsupportedVuePreprocessorError{
		Message: "Vue template uses unsupported preprocessor lang=" + jskit.JSONStringify(language),
	}
}

func (err *UnsupportedVuePreprocessorError) Error() string { return err.Message }

// UnterminatedVueComponentError is the error the TS class of that name throws; it travels as a panic value.
type UnterminatedVueComponentError struct {
	Message string
}

// newUnterminatedVueComponentError takes construct: 'opening tag' | 'comment' | 'top-level block'.
func newUnterminatedVueComponentError(construct string) *UnterminatedVueComponentError {
	return &UnterminatedVueComponentError{
		Message: "Vue template discovery stopped at an unterminated " + construct + ".",
	}
}

func (err *UnterminatedVueComponentError) Error() string { return err.Message }

// langAttribute is the value of the exact `lang` attribute of an opening tag; ignores `data-lang` and text inside other
// quoted values. "" stands for undefined: the callers treat a missing and an empty value alike.
func langAttribute(openingTag string) string {
	for _, match := range langAttributePattern.All(jskit.SliceFrom(openingTag, 1)) {
		if jskit.ToLowerCase(match.Groups[1]) != "lang" {
			continue
		}
		for group := 2; group <= 4; group++ {
			if value, matched := match.Group(group); matched {
				return value
			}
		}
		return ""
	}
	return ""
}

// vueTemplateStart is the offset of the top-level `<template>` block of a .vue file; ok is false when absent. Panics
// with *UnsupportedVuePreprocessorError on an unsupported `lang`, and with *UnterminatedVueComponentError when
// reportMalformed is set.
func vueTemplateStart(text string, reportMalformed bool) (start int, ok bool) {
	index := 0
	input := jsre.NewInput(text)
	var tagEnds []int
	for index < len(text) {
		relativeTagStart := strings.IndexByte(text[index:], '<')
		if relativeTagStart == -1 {
			return 0, false
		}
		tagStart := index + relativeTagStart
		if strings.HasPrefix(text[tagStart:], "<!--") {
			commentEnd := template.HtmlCommentEnd(text, tagStart)
			if commentEnd != -1 {
				index = commentEnd
				continue
			}
			if reportMalformed {
				panic(newUnterminatedVueComponentError("comment"))
			}
			return 0, false
		}
		name := ""
		if match := openingTagStartPattern.Exec(text[tagStart:min(tagStart+64, len(text))]); match != nil {
			name = match.Groups[1]
		}
		tagEnd := -1
		switch {
		case name == "":
		case tagEnds != nil:
			tagEnd = tagEnds[tagStart]
		default:
			if tagEnd = OpeningTagEnd(text, tagStart); tagEnd == -1 {
				// Every later tag may fail the same way after reading to the end, so the rest are answered at once.
				tagEnds = openingTagEnds(text)
			}
		}
		if name == "" || tagEnd == -1 {
			if name != "" && reportMalformed {
				panic(newUnterminatedVueComponentError("opening tag"))
			}
			index = tagStart + 1
			continue
		}
		if jskit.ToLowerCase(name) == "template" {
			language := langAttribute(text[tagStart:tagEnd])
			if language != "" && jskit.ToLowerCase(language) != "html" {
				panic(newUnsupportedVuePreprocessorError(language))
			}
			return tagStart, true
		}
		if tagEnd >= 2 && text[tagEnd-2] == '/' {
			index = tagEnd
			continue
		}
		blockEnd := skipBlock(input, name, tagEnd)
		if blockEnd == -1 {
			if reportMalformed {
				panic(newUnterminatedVueComponentError("top-level block"))
			}
			return 0, false
		}
		index = blockEnd
	}
	return 0, false
}

// ReadVueTemplate reads the top-level `<template>` block of a .vue file; nil when absent. Panics like the TS throws
// (see vueTemplateStart).
func ReadVueTemplate(file string, text string, options *VueTemplateOptions) *template.MarkupDocument {
	reportMalformed := false
	var observers *template.TemplateObservers
	if options != nil {
		reportMalformed = options.ReportMalformed
		observers = options.Observers
	}
	start, ok := vueTemplateStart(text, reportMalformed)
	if !ok {
		return nil
	}
	return template.VueBlockDocument(file, text, start, observers)
}

// MarkupDocument reads sibling scripts through fileSystem (siblingTemplateUrls); nil when the extension is unsupported.
func MarkupDocument(fileSystem vfs.FS, file string, text string, observers *template.TemplateObservers) *template.MarkupDocument {
	extension := jskit.ToLowerCase(extname(file))
	if extension == ".svelte" {
		return template.TemplateDocument(file, text, template.DialectSvelte, &template.TemplateDocumentOptions{Observers: observers})
	}
	if extension == ".vue" {
		return ReadVueTemplate(file, text, &VueTemplateOptions{Observers: observers})
	}
	if extension == ".html" || extension == ".htm" {
		sibling := siblingTemplateUrls(fileSystem, tspath.GetDirectoryPath(system.AbsolutePath(fileSystem, file)))
		styles, hasStyles := sibling.stylesByTemplate.Get(tspath.GetBaseFileName(file))
		angular := hasStyles || angularComponentTemplatePattern.Test(file)
		dialect := template.DialectHTML
		if angular {
			dialect = template.DialectAngular
		}
		document := template.TemplateDocument(file, text, dialect, nil)
		// An uninspected component may also use this template and override normal inline hiding.
		if angular {
			document.ComponentStyles = sibling.incomplete || styles
		}
		return document
	}
	return nil
}

type markupReview struct {
	line       int
	ruleID     string
	reason     string
	standalone bool
}

// WithReviewedReasons returns findings unchanged when no review marker applies.
func WithReviewedReasons(text string, findings []*rule.Finding) []*rule.Finding {
	if len(findings) == 0 || !containsReviewMarker(text) {
		return findings
	}
	lines := splitLines(text)
	comments := map[int]*markupReview{}
	cached := map[int]bool{}
	reportedIDRefReviews := map[int]bool{}

	reviewAt := func(line int) *markupReview {
		if cached[line] {
			return comments[line]
		}
		source := ""
		if line-1 >= 0 && line-1 < len(lines) {
			source = lines[line-1]
		}
		var review *markupReview
		if match := reviewCommentPattern.Exec(source); match != nil {
			review = &markupReview{
				line:       line,
				ruleID:     match.Groups[1],
				reason:     match.Groups[2],
				standalone: strings.HasPrefix(jskit.TrimStart(source), "<!--"),
			}
		}
		comments[line] = review
		cached[line] = true
		return review
	}

	reviewed := make([]*rule.Finding, 0, len(findings))
	for _, finding := range findings {
		line := 1
		if value, ok := finding.Get("line"); ok {
			line = value.(int)
		}
		above := reviewAt(line - 1)
		var aboveStandalone *markupReview
		if above != nil && above.standalone {
			aboveStandalone = above
		}
		var review *markupReview
		for _, entry := range []*markupReview{reviewAt(line), aboveStandalone} {
			if entry != nil && entry.ruleID == finding.RuleID() {
				review = entry
				break
			}
		}
		if review == nil {
			reviewed = append(reviewed, finding)
			continue
		}
		isIDRef := finding.RuleID() == "a11y-invalid-id-reference"
		repeated := isIDRef && reportedIDRefReviews[review.line]
		if isIDRef {
			reportedIDRefReviews[review.line] = true
		}
		contextualReason := "Reviewed in source: " + review.reason
		if repeated {
			contextualReason = "Reviewed in source at line " + jskit.NumberToString(float64(review.line)) + "."
		}
		reviewed = append(reviewed, withContextualReason(finding, contextualReason))
	}
	return reviewed
}

// withContextualReason is `{ ...finding, contextualReason }`: the copy keeps the finding's key order and its plans.
func withContextualReason(finding *rule.Finding, contextualReason string) *rule.Finding {
	copied := &rule.Finding{Object: *finding.Object.Clone()}
	if finding.Plans != nil {
		copied.Plans = finding.Plans.Clone()
	}
	return copied.Set("contextualReason", contextualReason)
}

func containsReviewMarker(text string) bool {
	for _, marker := range requestnode.ReviewMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// splitLines is `text.split(/\r?\n/)`.
func splitLines(text string) []string {
	return lineBreakPattern.Split(text)
}

type templateAnalysis struct {
	findings   []*rule.Finding
	skipReason string
}

// skipReasonOf is the `catch` of analyzeTemplateFile and readComponentBindings: the errors the TS handles give their
// message, any other panic value is thrown again by the caller. The unterminated Vue component error is only handled
// where the TS lists it.
func skipReasonOf(thrown any, handlesUnterminated bool) (string, bool) {
	switch err := thrown.(type) {
	case *UnsupportedVuePreprocessorError:
		return err.Message, true
	case *UnterminatedVueComponentError:
		return err.Message, handlesUnterminated
	case *template.TemplateBraceBudgetError:
		return err.Error(), true
	case *template.TemplateNestingLimitError:
		return err.Error(), true
	}
	return "", false
}

func analyzeTemplateFile(fileSystem vfs.FS, file string, text string, parsed *template.MarkupDocument) (result templateAnalysis) {
	defer func() {
		thrown := recover()
		if thrown == nil {
			return
		}
		reason, handled := skipReasonOf(thrown, false)
		if !handled {
			panic(thrown)
		}
		result = templateAnalysis{findings: []*rule.Finding{}, skipReason: reason}
	}()
	// Checked before the markup filter so an unsupported template is reported even in a file the filter would drop.
	readVue := parsed == nil && jskit.ToLowerCase(extname(file)) == ".vue"
	vueStart, hasVueStart := 0, false
	if readVue {
		vueStart, hasVueStart = vueTemplateStart(text, false)
	}
	if readVue && !hasVueStart {
		return templateAnalysis{findings: []*rule.Finding{}}
	}
	if isSkippedMarkup(file, text) {
		return templateAnalysis{findings: []*rule.Finding{}}
	}
	extension := jskit.ToLowerCase(extname(file))
	if extension != ".vue" && extension != ".svelte" && hasMinifiedLine(text) {
		return templateAnalysis{findings: []*rule.Finding{}, skipReason: "markup appears minified (line exceeds 5,000 characters outside quoted attributes)"}
	}
	if template.JinjaHtmlFile.Test(file) {
		markup, ok := template.MaskJinja(text)
		if !ok {
			return templateAnalysis{findings: []*rule.Finding{}, skipReason: "unsupported or unclosed Jinja directive"}
		}
		masked := template.TemplateDocument(file, markup, template.DialectHTML, nil)
		masked.Text = text
		return templateAnalysis{findings: WithReviewedReasons(text, corerules.CheckMarkupInFileSystem(fileSystem, masked))}
	}
	if extension == ".astro" {
		astro := template.AstroDocument(fileSystem, file, text)
		if astro == nil {
			return templateAnalysis{findings: []*rule.Finding{}, skipReason: "Astro compiler could not parse the static template"}
		}
		return templateAnalysis{findings: WithReviewedReasons(text, corerules.CheckMarkupInFileSystem(fileSystem, astro))}
	}
	document := parsed
	if document == nil {
		if hasVueStart {
			document = template.VueBlockDocument(file, text, vueStart, nil)
		} else {
			document = MarkupDocument(fileSystem, file, text, nil)
		}
	}
	if document == nil {
		return templateAnalysis{findings: []*rule.Finding{}}
	}
	findings := corerules.CheckMarkupInFileSystem(fileSystem, document)
	findings = append(findings, coreautofocus.CompetingAutofocusFindings(document)...)
	if len(findings) != 0 && extension == ".html" && strings.Contains(file, "dist-") &&
		sharedmisc.IsDistributionCopy(fileSystem, system.CurrentDirectory(fileSystem), file, text) {
		for index, finding := range findings {
			if finding.String("contextualReason") == "" {
				findings[index] = withContextualReason(finding, "This template matches the source copied into a compiler output directory. Update the source template and rebuild.")
			}
		}
	}
	return templateAnalysis{findings: WithReviewedReasons(text, findings)}
}

// HasRawHtmlToken reports whether the file text contains a raw-HTML token (`{@html` for Svelte, `v-html` otherwise).
func HasRawHtmlToken(file string, text string) bool {
	if strings.HasSuffix(jskit.ToLowerCase(file), ".svelte") {
		return rawHtmlTokenPattern.Test(text)
	}
	return strings.Contains(text, "v-html")
}

// ReadComponentBindings collects raw-HTML bindings and setup scripts of a Vue or Svelte component.
func ReadComponentBindings(file string, text string) (result ComponentBindings) {
	bindings := []template.RawHtmlBinding{}
	scripts := []string{}
	isSvelte := strings.HasSuffix(jskit.ToLowerCase(file), ".svelte")
	rawHtml := func(binding template.RawHtmlBinding) {
		bindings = append(bindings, binding)
	}
	script := func(source string, attributes []*template.MarkupAttribute, start int, end int) {
		if isSvelte {
			for _, attribute := range attributes {
				if attribute.Name == "module" || attribute.Name == "context" {
					return
				}
			}
		} else {
			hasStaticSetup := false
			for _, attribute := range attributes {
				if attribute.Name == "setup" && string(attribute.Value.Kind) == "static" {
					hasStaticSetup = true
					break
				}
			}
			if !hasStaticSetup {
				return
			}
		}
		scripts = append(scripts, source)
	}
	defer func() {
		thrown := recover()
		if thrown == nil {
			return
		}
		reason, handled := skipReasonOf(thrown, true)
		if !handled {
			panic(thrown)
		}
		result = ComponentBindings{Bindings: []template.RawHtmlBinding{}, Scripts: []string{}, SkipReason: reason}
	}()
	if isSkippedMarkup(file, text) {
		return ComponentBindings{Bindings: bindings, Scripts: scripts}
	}
	// Unsupported dialects cannot be ruled out with a native-template token prefilter.
	vueStart, hasVueStart := 0, false
	if !isSvelte {
		vueStart, hasVueStart = vueTemplateStart(text, true)
	}
	if !HasRawHtmlToken(file, text) {
		return ComponentBindings{Bindings: bindings, Scripts: scripts}
	}
	if isSvelte {
		template.TemplateDocument(file, text, template.DialectSvelte, &template.TemplateDocumentOptions{
			Observers: &template.TemplateObservers{RawHtml: rawHtml, Script: script},
		})
	} else if hasVueStart {
		template.VueBlockDocument(file, text, vueStart, &template.TemplateObservers{RawHtml: rawHtml})
		if len(bindings) > 0 {
			template.TemplateDocument(file, text, template.DialectVue, &template.TemplateDocumentOptions{
				Observers: &template.TemplateObservers{Script: script},
			})
		}
	}
	return ComponentBindings{Bindings: bindings, Scripts: scripts}
}

// AnalyzeTemplateFile reuses a performance document unless Angular requires its own dialect.
func AnalyzeTemplateFile(fileSystem vfs.FS, file, text string, parsed *template.MarkupDocument) ([]*rule.Finding, string) {
	if parsed != nil && jskit.ToLowerCase(extname(file)) == ".html" && isAngularTemplate(fileSystem, file) {
		parsed = nil
	}
	result := analyzeTemplateFile(fileSystem, file, text, parsed)
	return result.findings, result.skipReason
}
