// The tolerant tokenizer that reads HTML files and Vue, Svelte and Angular templates into the element model: it never
// throws, ignores end tags that match nothing and closes elements left open at the end of the region.
package template

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// htmlIntegrationPointsByRoot: integration points are namespace-specific: SVG's mtext is not a MathML text
// integration point.
var htmlIntegrationPointsByRoot = map[string]*jskit.Set[string]{
	"svg":  jskit.NewSet("foreignobject"),
	"math": jskit.NewSet("mi", "mo", "mn", "ms", "mtext"),
}

const maxBracePasses = 4

var rawTextCloserNames = []string{"script", "style", "textarea", "title"}

var undefinedShadow = jsre.MustCompile(`\bundefined\b|\\u`, "")
var scopedStyleBlock = jsre.MustCompile(`^<style\s+scoped\s*>([^<]*)<\/style>$`, "")
var classRule = jsre.MustCompile(`^\.([a-zA-Z_][\w-]*)\s*\{([^{}]*)\}\s*`, "")
var hiddenDisplayDeclaration = jsre.MustCompile(`^display\s*:\s*none\s*;?$`, "i")
var displayOverrideDeclaration = jsre.MustCompile(`(?:^|;)\s*(?:display|all)\s*:`, "i")

// asciiEqualFold is the case-insensitive comparison of the `i` flag for ASCII letters.
func asciiEqualFold(text string, name string) bool {
	if len(text) != len(name) {
		return false
	}
	for index := 0; index < len(name); index++ {
		character := text[index]
		if character >= 'A' && character <= 'Z' {
			character += 'a' - 'A'
		}
		if character != name[index] {
			return false
		}
	}
	return true
}

// closingTagNameAt reports whether `</name` (any case) starts at `index` and `(?=[\s/>])` (`(?=[\s>])` without
// allowSlash) follows it, for any of the names.
func closingTagNameAt(text string, index int, names []string, allowSlash bool) bool {
	if !strings.HasPrefix(text[min(index, len(text)):], "</") {
		return false
	}
	for _, name := range names {
		nameEnd := index + 2 + len(name)
		if nameEnd > len(text) || !asciiEqualFold(text[index+2:nameEnd], name) {
			continue
		}
		following := charAt(text, nameEnd)
		if isSpace, _ := isJavaScriptSpace(text, nameEnd); isSpace || following == '>' || (allowSlash && following == '/') {
			return true
		}
	}
	return false
}

// closingTagIndex is the offset of the first `</name(?=[\s/>])` (case-insensitive) at or after `from`, or -1.
func closingTagIndex(text string, from int, names []string) int {
	for index := from; index < len(text); {
		found := strings.Index(text[index:], "</")
		if found == -1 {
			return -1
		}
		index += found
		if closingTagNameAt(text, index, names, true) {
			return index
		}
		index++
	}
	return -1
}

func isPossibleButtonText(text string, position int, constructEnd int) bool {
	character := charAt(text, position)
	return (constructEnd == -1 && !isWhitespace(character)) ||
		character == '{' ||
		hasPrefixAt(text, "<![CDATA[", position) ||
		hasPrefixAt(text, "<%", position) ||
		hasPrefixAt(text, "<?", position)
}

func hasPrefixAt(text string, prefix string, position int) bool {
	return position >= 0 && position <= len(text) && strings.HasPrefix(text[position:], prefix)
}

func isTransparentTag(tagName string, dialect TemplateDialect) bool {
	if tagName == "template" {
		return dialect == DialectVue || dialect == DialectAngular
	}
	return tagName == "ng-template" || tagName == "ng-container" || tagName == "svelte:fragment"
}

func templateTagName(rawName string, dialect TemplateDialect, sfcWrapper bool) string {
	// Vue component names inside the selected SFC block and Svelte component names are case-sensitive.
	if dialect == DialectHTML || dialect == DialectAngular || sfcWrapper {
		return jskit.ToLowerCase(rawName)
	}
	return rawName
}

func selfClosesTag(dialect TemplateDialect, stack []*openElement, tagName string, isSelfClosing bool) bool {
	if !isSelfClosing {
		return false
	}
	// Standalone HTML ignores the slash on non-void elements. Keep existing foreign and template boundaries.
	if dialect != DialectHTML || foreignContentRoots.Has(tagName) {
		return true
	}
	// foreignObject and MathML text integration points parse their content as HTML, so the slash is ignored.
	rootIndex := -1
	for index := len(stack) - 1; index >= 0; index-- {
		if foreignContentRoots.Has(stack[index].tagName) {
			rootIndex = index
			break
		}
	}
	if rootIndex < 0 {
		return false
	}
	integrationPoints := htmlIntegrationPointsByRoot[stack[rootIndex].tagName]
	for _, ancestor := range stack[rootIndex+1:] {
		if integrationPoints != nil && integrationPoints.Has(ancestor.tagName) {
			return false
		}
	}
	return true
}

// deepElementScope: an element past the nesting limit is emitted on its own, so the names it binds shadow the elements
// until its end tag closes it, not the rest of the over-depth region.
type deepElementScope struct {
	matchKey string
	names    []string
}

// templateParser is TemplateParser.
type templateParser struct {
	position     int
	dialect      TemplateDialect
	observers    *TemplateObservers
	source       *TemplateSource
	stack        []*openElement
	attributes   *attributeScanner
	scopes       *svelteScopeTracker
	braceContext *svelteBraceContext
	// deepScopes are the open elements past the nesting limit, which become siblings here: their bindings stay in
	// scope until their end tag instead of the enclosing element closing. A self-closing element has no content, so it
	// binds nothing.
	deepScopes        []deepElementScope
	deepNameCounts    *jskit.Map[string, int]
	deepNamesSnapshot *jskit.Set[string]
	// deepScopesRetained: past the scope budget every name written in the over-depth region is retained until the
	// region closes, which can only add contextual findings and keeps a pathological template from growing the
	// per-element scopes.
	deepScopesRetained       bool
	braceWorkLeft            int
	truncatedVueScopes       bool
	svelteUndefinedClicks    map[*MarkupAttribute]bool
	svelteMayShadowUndefined bool
	angularBlocks            *angularBlockTracker
	nextRawTextCloser        int
	dynamicClosers           map[int]int
}

// templateRegion is the part of a file a parser reads: text from start to end, in one dialect.
type templateRegion struct {
	text    string
	dialect TemplateDialect
	start   int
	end     int
}

func newTemplateParser(region templateRegion, sourcePosition PositionAt, observers *TemplateObservers) *templateParser {
	text, dialect, start, end := region.text, region.dialect, region.start, region.end
	parser := &templateParser{
		position:          start,
		dialect:           dialect,
		observers:         observers,
		scopes:            newSvelteScopeTracker(),
		deepNameCounts:    jskit.NewMap[string, int](),
		braceWorkLeft:     (end - start) * maxBracePasses,
		nextRawTextCloser: -1,
	}
	parser.source = newTemplateSource(text, end, sourcePosition)
	if dialect == DialectAngular {
		parser.angularBlocks = newAngularBlockTracker(parser.source)
	}
	parser.stack = []*openElement{
		parser.openElement(openElementInit{
			tagName:             "",
			matchKey:            "",
			offset:              0,
			attributes:          []*MarkupAttribute{},
			hasSpreadAttributes: false,
			isConditional:       false,
			isTransparent:       false,
		}),
	}
	parser.attributes = &attributeScanner{
		dialect:         dialect,
		source:          parser.source,
		scanBrace:       parser.closingBrace,
		collectRawHtml:  observers != nil && observers.RawHtml != nil,
		collectVueLoops: observers != nil && observers.VueLoopScope != nil,
		onSvelteUndefinedClick: func(attribute *MarkupAttribute) {
			if parser.svelteUndefinedClicks == nil {
				parser.svelteUndefinedClicks = map[*MarkupAttribute]bool{}
			}
			parser.svelteUndefinedClicks[attribute] = true
		},
	}
	if observers != nil {
		parser.attributes.onAttribute = observers.Attribute
	}
	parser.braceContext = &svelteBraceContext{
		stack:         &parser.stack,
		lineAndColumn: func(offset int) LineColumn { return parser.source.lineAndColumn(offset) },
		observers:     observers,
	}
	return parser
}

func (p *templateParser) nextOffset() int {
	return p.position
}

func (p *templateParser) readRegion(singleRoot bool) {
	for p.position < p.source.End {
		element := p.top()
		next := p.readConstruct(p.position, singleRoot && len(p.stack) == 1)
		if element.trackButtonText && isPossibleButtonText(p.source.Text, p.position, next) {
			element.hasPossibleDirectText = true
		}
		if next == -1 {
			p.position = p.position + 1
		} else {
			p.position = next
		}
		if singleRoot && len(p.stack) == 1 {
			break
		}
	}
}

// readRegionGuarded reads the region and hands a budget error to the caller's observer when it opted in; any other
// panic, and the budget error of a caller without the observer, goes on.
func (p *templateParser) readRegionGuarded(singleRoot bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			budgetError, isBudgetError := recovered.(*TemplateBraceBudgetError)
			if !isBudgetError || p.observers == nil || p.observers.OnBudgetExceeded == nil {
				panic(recovered)
			}
			p.observers.OnBudgetExceeded(budgetError.Error())
		}
	}()
	p.readRegion(singleRoot)
}

func (p *templateParser) parse(singleRoot bool) []*MarkupElement {
	p.readRegionGuarded(singleRoot)
	p.closeDownTo(1)
	roots := *p.stack[0].children
	undefinedClicks := p.svelteUndefinedClicks
	if undefinedClicks != nil && !p.svelteMayShadowUndefined {
		dropUndefinedClicks(roots, undefinedClicks)
	}
	return roots
}

// dropUndefinedClicks removes the click handlers that are `undefined`, except where an element's scope shadows it.
func dropUndefinedClicks(roots []*MarkupElement, undefinedClicks map[*MarkupAttribute]bool) {
	for _, element := range WalkElements(roots) {
		if element.ScopedNames != nil && element.ScopedNames.Has("undefined") {
			continue
		}
		isUndefinedClick := false
		for _, attribute := range element.Attributes {
			if undefinedClicks[attribute] {
				isUndefinedClick = true
				break
			}
		}
		if !isUndefinedClick {
			continue
		}
		kept := []*MarkupAttribute{}
		for _, attribute := range element.Attributes {
			if !undefinedClicks[attribute] {
				kept = append(kept, attribute)
			}
		}
		element.Attributes = kept
	}
}

func (p *templateParser) top() *openElement {
	return p.stack[len(p.stack)-1]
}

func (p *templateParser) openElement(init openElementInit) *openElement {
	position := p.source.lineAndColumn(init.offset)
	children := []*MarkupElement{}
	return &openElement{
		tagName:             init.tagName,
		matchKey:            init.matchKey,
		isIntrinsic:         isIntrinsicTagName(init.tagName),
		isTransparent:       init.isTransparent,
		attributes:          init.attributes,
		hasSpreadAttributes: init.hasSpreadAttributes,
		isConditional:       init.isConditional,
		vueLiteral:          init.vueLiteral,
		scopedNames:         jskit.NewSet(init.scopedNames...),
		children:            &children,
		line:                position.Line,
		column:              position.Column,
	}
}

// readConstruct is the end of the construct starting at `at`, or -1 when `at` is plain text.
func (p *templateParser) readConstruct(at int, sfcWrapper bool) int {
	character := charAt(p.source.Text, at)
	if character == '<' {
		return p.readMarkup(at, sfcWrapper)
	}
	if p.angularBlocks != nil {
		return p.readAngularConstruct(at, character, p.angularBlocks)
	}
	if character == '{' {
		return p.readBrace(at)
	}
	// Read literal label text as a run so whitespace references count as whitespace.
	if p.dialect == DialectHTML && p.top().tagName == "label" {
		text := p.source.Text[at:p.source.End]
		if end := strings.IndexAny(text, "<{"); end >= 0 {
			text = text[:end]
		}
		if jskit.Trim(normalizeBlankName(p.dialect, text)) != "" {
			p.top().hasPossibleDirectText = true
		}
		return at + len(text)
	}
	return -1
}

func (p *templateParser) readAngularConstruct(at int, character byte, blocks *angularBlockTracker) int {
	if character == '@' {
		return blocks.openBlock(at)
	}
	if character == '}' {
		blocks.closeBrace()
		return at + 1
	}
	if character != '{' {
		return -1
	}
	end := p.readBrace(at)
	if end == -1 {
		blocks.openBrace()
	}
	return end
}

func isAsciiLetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

func (p *templateParser) readMarkup(at int, sfcWrapper bool) int {
	text := p.source.Text
	following := charAt(text, at+1)
	isServerHtml := p.dialect == DialectHTML
	if isServerHtml && following == '%' && p.source.indexWithin("%>", at+2) != -1 {
		return p.source.skipUntil("%>", at+2)
	}
	if following == '?' {
		closer := ">"
		if isServerHtml {
			closer = "?>"
		}
		return p.source.skipUntil(closer, at+2)
	}
	if hasPrefixAt(text, "<!--", at) {
		end := HtmlCommentEnd(text, at)
		if end == -1 {
			return p.source.End
		}
		return min(end, p.source.End)
	}
	if hasPrefixAt(text, "<![CDATA[", at) {
		return p.source.skipUntil("]]>", at+9)
	}
	if following == '!' {
		return p.source.skipUntil(">", at+2)
	}
	if isServerHtml && following == '/' && charAt(text, at+2) == '{' {
		return p.source.skipUntil(">", at+3)
	}
	if isServerHtml && following == '{' {
		return p.skipDynamicTag(at)
	}
	if following == '/' && isAsciiLetter(charAt(text, at+2)) {
		return p.readEndTag(at)
	}
	if isAsciiLetter(following) {
		return p.readStartTag(at, sfcWrapper)
	}
	return -1
}

// skipDynamicTag skips `<{...}>` and its uncertain body. The body ends at the dynamic closing tag that balances the
// opening one; without it, at the first literal raw-text closer, because the dynamic name may be `script` or `style`
// and a `/` does not self-close those.
func (p *templateParser) skipDynamicTag(at int) int {
	parsed := p.attributes.parse(at+1, "")
	// A server-rendered {{ name }} may emit a non-void HTML tag, where a slash does not close it.
	if parsed.isSelfClosing && !hasPrefixAt(p.source.Text, "<{{", at) {
		return parsed.next
	}
	closeStart := p.matchingDynamicCloser(parsed.next)
	if closeStart != -1 {
		return p.source.skipUntil(">", closeStart+3)
	}
	if parsed.isSelfClosing {
		return parsed.next
	}
	if p.nextRawTextCloser < parsed.next {
		closerIndex := closingTagIndex(p.source.Text, parsed.next, rawTextCloserNames)
		if closerIndex == -1 {
			closerIndex = p.source.End
		}
		p.nextRawTextCloser = closerIndex
	}
	if p.nextRawTextCloser < p.source.End {
		return p.source.skipUntil(">", p.nextRawTextCloser)
	}
	return parsed.next
}

// matchingDynamicCloser is the `</{` that closes the dynamic tag opened just before `from`, stepping over balanced
// dynamic tags inside.
func (p *templateParser) matchingDynamicCloser(from int) int {
	if closer, known := p.dynamicClosers[from]; known {
		return closer
	}
	if p.source.indexWithin("</{", from) == -1 {
		return -1
	}
	// An unclosed outer tag leaves its children for the main parser. Record
	// their answers now, including unmatched tags, to avoid rescanning suffixes.
	if p.dynamicClosers == nil {
		p.dynamicClosers = make(map[int]int)
	}
	stack := []int{from}
	text := p.source.Text[:p.source.End]
	for cursor := from; cursor < len(text); {
		offset := strings.IndexByte(text[cursor:], '<')
		if offset < 0 {
			break
		}
		start := cursor + offset
		switch {
		case strings.HasPrefix(text[start:], "</{"):
			last := len(stack) - 1
			if last == 0 {
				return start
			}
			p.dynamicClosers[stack[last]] = start
			stack = stack[:last]
			cursor = start + 3
		case strings.HasPrefix(text[start:], "<{"):
			nested := p.attributes.parse(start+1, "")
			if !nested.isSelfClosing {
				stack = append(stack, nested.next)
			}
			cursor = nested.next
		default:
			cursor = start + 1
		}
	}
	for _, unmatched := range stack {
		p.dynamicClosers[unmatched] = -1
	}
	return -1
}

// isSnippetShadowingUndefined is `/^#snippet\s+(?:undefined\b|\\u)/.test(content)`.
func isSnippetShadowingUndefined(content string) bool {
	if !strings.HasPrefix(content, "#snippet") {
		return false
	}
	cursor := len("#snippet")
	spaceStart := cursor
	for {
		isSpace, width := isJavaScriptSpace(content, cursor)
		if !isSpace {
			break
		}
		cursor += width
	}
	if cursor == spaceStart {
		return false
	}
	if strings.HasPrefix(content[cursor:], "undefined") {
		after := cursor + len("undefined")
		return after == len(content) || !isWordCharacter(content[after])
	}
	return strings.HasPrefix(content[cursor:], "\\u")
}

func (p *templateParser) readBrace(at int) int {
	text := p.source.Text
	if p.dialect == DialectSvelte {
		end := p.closingBrace(at)
		if end != -1 {
			content := jskit.TrimStart(sliceText(text, at+1, end-1))
			// A snippet declaration binds its name in the containing scope, including earlier markup.
			if isSnippetShadowingUndefined(content) {
				p.svelteMayShadowUndefined = true
			}
			p.scopes.trackConditional(content)
			if p.observers != nil && p.observers.SvelteTag != nil {
				p.observers.SvelteTag(SvelteTag{Content: content, Start: at, End: end})
			}
			p.scopes.observeBrace(at, content, p.braceContext)
		}
		return end
	}
	if charAt(text, at+1) == '#' && p.dialect == DialectHTML {
		return p.source.skipUntil("#}", at+2)
	}
	if charAt(text, at+1) == '%' && p.dialect == DialectHTML {
		if p.source.indexWithin("%}", at+2) == -1 {
			return -1
		}
		return p.source.skipUntil("%}", at+2)
	}
	if charAt(text, at+1) != '{' || p.source.indexWithin("}}", at+2) == -1 {
		return -1
	}
	if p.dialect == DialectVue || p.dialect == DialectAngular {
		close := p.closingBrace(at + 1)
		if close != -1 && close < p.source.End && charAt(text, close) == '}' {
			return close + 1
		}
		return -1
	}
	return p.source.skipUntil("}}", at+2)
}

// closingBrace is the offset just after a balanced expression, or -1 if its closing brace is missing.
func (p *templateParser) closingBrace(open int) int {
	if p.source.indexWithin("}", open) == -1 {
		return -1
	}
	consume := func(work int) {
		p.braceWorkLeft -= work
		if p.braceWorkLeft < 0 {
			panic(&TemplateBraceBudgetError{})
		}
	}
	close := SvelteBraceEnd(p.source.Text, open, p.source.End, consume)
	if close == -1 {
		return -1
	}
	return close + 1
}

func (p *templateParser) readEndTag(at int) int {
	text := p.source.Text
	nameEnd := at + 2
	for nameEnd < p.source.End && !isWhitespace(charAt(text, nameEnd)) && charAt(text, nameEnd) != '/' && charAt(text, nameEnd) != '>' {
		nameEnd++
	}
	rawName := sliceText(text, at+2, nameEnd)
	wrapper := p.dialect == DialectVue && len(p.stack) == 2 && p.top().tagName == "template"
	matchKey := templateTagName(rawName, p.dialect, wrapper)
	close := p.source.indexWithin(">", nameEnd)
	afterTag := p.source.End
	if close != -1 {
		afterTag = close + 1
	}
	// An over-depth element is opened inside every element on the stack, so an end tag that names one closes it and the
	// over-depth scopes opened inside it before a same-named tracked ancestor, which stays open for its own end tag.
	for _, scope := range p.deepScopes {
		if scope.matchKey == matchKey {
			p.closeDeepScope(matchKey)
			return afterTag
		}
	}
	openIndex := -1
	for index := len(p.stack) - 1; index > 0; index-- {
		if p.stack[index].matchKey == matchKey {
			openIndex = index
			break
		}
	}
	// In HTML, a label end tag is ignored if a special element is still open inside that label.
	if p.dialect == DialectHTML && matchKey == "label" && openIndex > 0 {
		for index, frame := range p.stack {
			if index > openIndex && specialEndTagBoundaries.Has(frame.tagName) {
				return afterTag
			}
		}
	}
	if openIndex > 0 {
		p.closeDownTo(openIndex)
	} else {
		// An end tag that matches nothing on the stack closes the over-depth element that opened it.
		p.closeDeepScope(matchKey)
	}
	return afterTag
}

func (p *templateParser) closeDownTo(depth int) {
	for len(p.stack) > depth {
		p.closeTop()
	}
}

func (p *templateParser) closeTop() {
	if len(p.stack) == 0 {
		return
	}
	frame := p.stack[len(p.stack)-1]
	p.stack = p.stack[:len(p.stack)-1]
	if len(p.stack) <= maxOpenElements {
		p.closeDeepRegion()
	}
	if frame.scopedNames.Len() > 0 {
		p.scopes.markScopeChanged()
	}
	if frame.isTransparent {
		return
	}
	element := &MarkupElement{
		TagName:             frame.tagName,
		IsIntrinsic:         frame.isIntrinsic,
		Attributes:          frame.attributes,
		HasSpreadAttributes: frame.hasSpreadAttributes,
		StaticText:          frame.staticText,
		Children:            *frame.children,
		Line:                frame.line,
		Column:              frame.column,
	}
	if frame.trackButtonText && !frame.hasPossibleDirectText {
		element.HasOnlyElementChildren = true
	}
	// A template branch or loop body renders as the source shows whenever it renders, like a JSX branch; snippet and
	// ng-template content is left to the component that renders it, like a JSX render slot.
	if frame.isConditional {
		element.IsConditional = true
		if !frame.isTemplateContent {
			element.RendersAsWritten = true
		}
	}
	if frame.vuePre {
		element.VuePre = true
	}
	if frame.templateScopes != nil && frame.templateScopes.Len() > 0 {
		element.ScopedNames = frame.templateScopes
	}
	parent := p.top()
	*parent.children = append(*parent.children, element)
	if frame.vueLoop && !p.truncatedVueScopes && p.observers != nil && p.observers.VueLoopScope != nil {
		ancestors := make([]*jskit.Set[string], 0, len(p.stack))
		for _, ancestor := range p.stack {
			ancestors = append(ancestors, ancestor.scopedNames)
		}
		p.observers.VueLoopScope(element, ancestors)
	}
}

// currentDeepNames are the names the open over-depth elements bind, as one snapshot shared by their siblings.
func (p *templateParser) currentDeepNames() *jskit.Set[string] {
	if p.deepNameCounts.Len() == 0 {
		return nil
	}
	if p.deepNamesSnapshot == nil {
		p.deepNamesSnapshot = jskit.NewSet(p.deepNameCounts.Keys()...)
	}
	return p.deepNamesSnapshot
}

func (p *templateParser) openDeepScope(matchKey string, names *jskit.Set[string]) {
	if p.deepScopesRetained || len(p.deepScopes) >= maxOpenElements {
		p.deepScopesRetained = true
		p.deepScopes = p.deepScopes[:0]
	} else {
		p.deepScopes = append(p.deepScopes, deepElementScope{matchKey: matchKey, names: names.Values()})
	}
	if names.Len() == 0 {
		return
	}
	for _, name := range names.Values() {
		count, _ := p.deepNameCounts.Get(name)
		p.deepNameCounts.Set(name, count+1)
	}
	p.deepNamesSnapshot = nil
}

// closeDeepScope closes the innermost over-depth element this end tag names, and every element opened inside it.
func (p *templateParser) closeDeepScope(matchKey string) {
	index := -1
	for position := len(p.deepScopes) - 1; position >= 0; position-- {
		if p.deepScopes[position].matchKey == matchKey {
			index = position
			break
		}
	}
	if index < 0 {
		return
	}
	for len(p.deepScopes) > index {
		p.popDeepScope()
	}
}

func (p *templateParser) popDeepScope() {
	if len(p.deepScopes) == 0 {
		return
	}
	scope := p.deepScopes[len(p.deepScopes)-1]
	p.deepScopes = p.deepScopes[:len(p.deepScopes)-1]
	if len(scope.names) == 0 {
		return
	}
	for _, name := range scope.names {
		current, found := p.deepNameCounts.Get(name)
		if !found {
			current = 1
		}
		remaining := current - 1
		if remaining > 0 {
			p.deepNameCounts.Set(name, remaining)
		} else {
			p.deepNameCounts.Delete(name)
		}
	}
	p.deepNamesSnapshot = nil
}

func (p *templateParser) closeDeepRegion() {
	if len(p.deepScopes) == 0 && !p.deepScopesRetained && p.deepNameCounts.Len() == 0 {
		return
	}
	p.deepScopes = p.deepScopes[:0]
	p.deepScopesRetained = false
	p.deepNameCounts = jskit.NewMap[string, int]()
	p.deepNamesSnapshot = nil
}

func (p *templateParser) notifyRawHtml(frame *openElement, rawHtml []rawHtmlAttribute) {
	if frame.vueLiteral || p.observers == nil || p.observers.RawHtml == nil || len(rawHtml) == 0 {
		return
	}
	scopes := make([]*jskit.Set[string], 0, len(p.stack)+1)
	for _, ancestor := range p.stack {
		scopes = append(scopes, ancestor.scopedNames)
	}
	scopes = append(scopes, frame.scopedNames)
	for _, binding := range rawHtml {
		position := p.source.lineAndColumn(binding.offset)
		p.observers.RawHtml(RawHtmlBinding{Expression: binding.expression, Line: position.Line, Column: position.Column, Scopes: scopes})
	}
}

// isInConditionalBlock: markup inside a Svelte `{#if}` / `{#each}` / `{#await}` / `{#snippet}` or an Angular
// control-flow block.
func (p *templateParser) isInConditionalBlock() bool {
	return p.scopes.conditionalBlockOpen() || (p.angularBlocks != nil && p.angularBlocks.conditionalBlockOpen())
}

// isTemplateContent: markup a component may render with its own arguments: a Svelte snippet or an Angular ng-template.
func (p *templateParser) isTemplateContent(tagName string, parent *openElement) bool {
	return p.scopes.snippetBlockOpen() || tagName == "ng-template" || (parent.isTransparent && parent.isTemplateContent)
}

func (p *templateParser) readStartTag(at int, sfcWrapper bool) int {
	text := p.source.Text
	nameEnd := at + 1
	for nameEnd < p.source.End && !isWhitespace(charAt(text, nameEnd)) && charAt(text, nameEnd) != '/' && charAt(text, nameEnd) != '>' {
		nameEnd++
	}
	rawName := sliceText(text, at+1, nameEnd)
	tagName := templateTagName(rawName, p.dialect, sfcWrapper)
	parsed := p.attributes.parse(nameEnd, tagName)
	if p.dialect == DialectHTML {
		p.applyImpliedClosures(tagName)
	}
	parent := p.top()
	frame := p.openElement(openElementInit{
		tagName:             tagName,
		matchKey:            tagName,
		offset:              at,
		attributes:          parsed.attributes,
		hasSpreadAttributes: parsed.hasSpreadAttributes,
		// An ng-template renders only when instantiated, so its content is uncertain.
		isConditional: parsed.isConditional ||
			tagName == "ng-template" ||
			p.isInConditionalBlock() ||
			(parent.isTransparent && parent.isConditional),
		isTransparent: isTransparentTag(tagName, p.dialect),
		vueLiteral:    p.top().vueLiteral || parsed.vuePre,
		scopedNames:   parsed.scopedNames,
	})
	// Rendered template wrappers disappear from the output, so carry v-pre into their children.
	// The SFC block itself is outside the compiled content.
	if p.top().vuePre || (!sfcWrapper && parsed.vuePre) {
		frame.vuePre = true
	}
	frame.isTemplateContent = parsed.externalThen || p.isTemplateContent(tagName, parent)
	// Track SVG text only in an icon directly inside a button and its groups.
	switch tagName {
	case "label":
		frame.trackButtonText = p.dialect == DialectHTML
	case "svg":
		frame.trackButtonText = parent.tagName == "button"
	case "g":
		frame.trackButtonText = parent.trackButtonText && (parent.tagName == "svg" || parent.tagName == "g")
	default:
		frame.trackButtonText = textTrackedTags.Has(tagName)
	}
	inheritedScopes := p.scopes.elementScopes(frame, p.stack)
	deepNames := p.currentDeepNames()
	scopes := inheritedScopes
	if deepNames != nil {
		scopes = jskit.NewSet[string]()
		if inheritedScopes != nil {
			for _, name := range inheritedScopes.Values() {
				scopes.Add(name)
			}
		}
		for _, name := range deepNames.Values() {
			scopes.Add(name)
		}
	}
	if scopes != nil && scopes.Len() > 0 {
		frame.templateScopes = scopes
	}
	isIntrinsicLower := isIntrinsicTagName(tagName)
	selfCloses := selfClosesTag(p.dialect, p.stack, tagName, parsed.isSelfClosing)
	hasNoChildren := selfCloses || (isIntrinsicLower && VoidElements.Has(tagName))
	isTooDeep := len(p.stack) > maxOpenElements
	p.trackVueLoop(frame, &parsed, isTooDeep)
	if isTooDeep && !hasNoChildren && p.observers != nil && p.observers.RawHtml != nil {
		panic(&TemplateNestingLimitError{})
	}
	p.notifyRawHtml(frame, parsed.rawHtml)
	p.setFrameStaticText(frame, tagName, parsed.next, selfCloses, parsed.isSelfClosing)
	if hasNoChildren || isTooDeep {
		if isTooDeep && !hasNoChildren {
			p.openDeepScope(frame.matchKey, frame.scopedNames)
		}
		p.stack = append(p.stack, frame)
		p.closeTop()
		return parsed.next
	}
	if isIntrinsicLower && rawTextElements.Has(tagName) {
		return p.readRawText(frame, parsed.next)
	}
	if frame.isTransparent {
		frame.children = parent.children
		if parent.trackButtonText {
			parent.hasPossibleDirectText = true
		}
	}
	p.stack = append(p.stack, frame)
	if frame.scopedNames.Len() > 0 {
		p.scopes.markScopeChanged()
	}
	return parsed.next
}

// trackVueLoop records `<li v-for>` for the per-loop scope observer, and stops reporting once the nesting limit
// truncates it.
func (p *templateParser) trackVueLoop(frame *openElement, parsed *parsedAttributes, isTooDeep bool) {
	if parsed.vueLoop {
		frame.vueLoop = true
	}
	if isTooDeep && p.observers != nil && p.observers.VueLoopScope != nil {
		p.truncatedVueScopes = true
	}
}

func (p *templateParser) setFrameStaticText(frame *openElement, tagName string, contentStart int, selfCloses bool, isSelfClosing bool) {
	if selfCloses {
		if tagName == "title" && isSelfClosing {
			empty := ""
			frame.staticText = &empty
		}
		return
	}
	if tagName == "a" {
		frame.staticText = p.literalText(contentStart, "a")
	} else if tagName == "caption" {
		frame.staticText = p.literalText(contentStart, "caption")
	}
}

// literalText is the literal text up to a closing tag, or nil when markup interrupts it. It reads
// `/([^<{}]*)<\/name(?=[\s>])/iy` in place at `contentStart`.
func (p *templateParser) literalText(contentStart int, closingTagName string) *string {
	text := p.source.Text
	cursor := contentStart
	for cursor < len(text) && text[cursor] != '<' && text[cursor] != '{' && text[cursor] != '}' {
		cursor++
	}
	if !closingTagNameAt(text, cursor, []string{closingTagName}, false) {
		return nil
	}
	literal := text[contentStart:cursor]
	if contentStart+len(literal) < p.source.End {
		return &literal
	}
	return nil
}

func (p *templateParser) applyImpliedClosures(tagName string) {
	if tagName == "button" {
		boundary := -1
		for index := len(p.stack) - 1; index >= 0; index-- {
			matchKey := p.stack[index].matchKey
			if matchKey == "button" || buttonScopeBoundaries.Has(matchKey) || foreignContentRoots.Has(matchKey) {
				boundary = index
				break
			}
		}
		if boundary >= 0 && p.stack[boundary].matchKey == "button" {
			p.closeDownTo(boundary)
		}
		return
	}
	closable, found := impliedClosures[tagName]
	if !found {
		return
	}
	for len(p.stack) > 1 && closable.Has(p.top().matchKey) {
		p.closeTop()
	}
}

// readRawText reads the body of script/style/textarea/title up to its end tag without looking for markup in it.
func (p *templateParser) readRawText(frame *openElement, bodyStart int) int {
	text := p.source.Text
	matchIndex := closingTagIndex(text, bodyStart, []string{frame.tagName})
	bodyEnd := p.source.End
	if matchIndex != -1 && matchIndex < p.source.End {
		bodyEnd = matchIndex
	}
	if frame.tagName == "script" && len(p.stack) == 1 && matchIndex != -1 {
		if p.dialect == DialectSvelte || (p.observers != nil && p.observers.Script != nil) {
			script := sliceText(text, bodyStart, bodyEnd)
			// An escaped identifier can also shadow the global. Keep the handler when script scope is uncertain.
			if p.dialect == DialectSvelte && undefinedShadow.Test(script) {
				p.svelteMayShadowUndefined = true
			}
			if p.observers != nil && p.observers.Script != nil {
				p.observers.Script(script, frame.attributes, bodyStart, bodyEnd)
			}
		}
	}
	p.stack = append(p.stack, frame)
	if frame.tagName == "title" {
		body := sliceText(text, bodyStart, bodyEnd)
		if !strings.ContainsAny(body, "<{") {
			body = normalizeBlankName(p.dialect, body)
			frame.staticText = &body
		}
	}
	p.closeTop()
	close := p.source.indexWithin(">", bodyEnd)
	if close == -1 {
		return p.source.End
	}
	return close + 1
}

// TemplateDocumentOptions is the options object of templateDocument. End is nil for the TS default, the end of the
// text.
type TemplateDocumentOptions struct {
	Start     int
	End       *int
	Observers *TemplateObservers
}

// TemplateDocument parses the region `[start, end)` of `text` as markup of the given dialect. `text` is always the full
// text of the file (the document keeps it and every position refers to it), so a Vue `<template>` block or an inline
// Angular template is addressed by its region rather than sliced out. Pass nil options for the defaults.
func TemplateDocument(file string, text string, dialect TemplateDialect, options *TemplateDocumentOptions) *MarkupDocument {
	start := 0
	end := len(text)
	var observers *TemplateObservers
	if options != nil {
		start = options.Start
		if options.End != nil {
			end = *options.End
		}
		observers = options.Observers
	}
	roots := newTemplateParser(templateRegion{text: text, dialect: dialect, start: start, end: min(end, len(text))}, nil, observers).parse(false)
	return &MarkupDocument{File: file, Roots: roots, Text: text, StandaloneHtml: dialect == DialectHTML}
}

// hasVueStyleBlock: only top-level SFC blocks supply component styles. Reuse the tokenizer to skip comments, quoted
// attributes and script bodies without running template observers outside the template.
func hasVueStyleBlock(region string) bool {
	if openingTagIndex(region, "style") == -1 {
		return false
	}
	blocks := newTemplateParser(templateRegion{text: region, dialect: DialectVue, end: len(region)}, nil, nil).parse(false)
	for _, block := range blocks {
		if jskit.ToLowerCase(block.TagName) == "style" {
			return true
		}
	}
	return false
}

// openingTagIndex is the offset of the first `<name(?=[\s/>])` (case-insensitive), or -1: the test
// `/<style(?=[\s/>])/i` of hasVueStyleBlock.
func openingTagIndex(text string, name string) int {
	for index := 0; index < len(text); {
		found := strings.IndexByte(text[index:], '<')
		if found == -1 {
			return -1
		}
		index += found
		nameEnd := index + 1 + len(name)
		if nameEnd <= len(text) && asciiEqualFold(text[index+1:nameEnd], name) {
			following := charAt(text, nameEnd)
			if isSpace, _ := isJavaScriptSpace(text, nameEnd); isSpace || following == '>' || following == '/' {
				return index
			}
		}
		index++
	}
	return -1
}

// vueClassDisplay: only infer visibility from a single scoped block of flat class selectors. Conditional, nested and
// repeated rules can change the cascade, so leave their visibility unknown. nil is the TS `undefined`.
func vueClassDisplay(suffix string) *ScopedDisplay {
	if !strings.Contains(strings.ToLower(suffix), "display") {
		return nil
	}
	block := scopedStyleBlock.Exec(jskit.Trim(suffix))
	if block == nil {
		return nil
	}
	body, _ := block.Group(1)
	css := jskit.Trim(body)
	if strings.Contains(css, "/*") || strings.Contains(css, "\\") {
		return nil
	}
	seen := jskit.NewSet[string]()
	hidden := jskit.NewSet[string]()
	overrides := jskit.NewSet[string]()
	input := jsre.NewInput(css)
	for position := 0; position < len(css); {
		match := classRule.ExecTail(input, position)
		if match == nil {
			return nil
		}
		className, _ := match.Group(1)
		declarations, _ := match.Group(2)
		if seen.Has(className) {
			return nil
		}
		seen.Add(className)
		if hiddenDisplayDeclaration.Test(jskit.Trim(declarations)) {
			hidden.Add(className)
		} else if displayOverrideDeclaration.Test(declarations) {
			overrides.Add(className)
		}
		position += len(match.Groups[0])
	}
	if hidden.Len() == 0 {
		return nil
	}
	return &ScopedDisplay{Hidden: hidden, Overrides: overrides}
}

// VueBlockDocument parses the selected SFC block until its matching end tag, using the markup parser's normal token
// boundaries.
func VueBlockDocument(file string, text string, start int, observers *TemplateObservers) *MarkupDocument {
	parser := newTemplateParser(templateRegion{text: text, dialect: DialectVue, start: start, end: len(text)}, nil, observers)
	roots := parser.parse(true)
	suffix := sliceText(text, parser.nextOffset(), len(text))
	precedingStyles := hasVueStyleBlock(sliceText(text, 0, start))
	var scopedDisplay *ScopedDisplay
	if !precedingStyles {
		scopedDisplay = vueClassDisplay(suffix)
	}
	return &MarkupDocument{
		File:            file,
		Text:            text,
		ComponentStyles: precedingStyles || hasVueStyleBlock(suffix),
		ScopedDisplay:   scopedDisplay,
		Roots:           roots,
	}
}

// MappedAngularDocument is mappedAngularDocument.
func MappedAngularDocument(file string, text string, sourcePosition PositionAt) *MarkupDocument {
	roots := newTemplateParser(templateRegion{text: text, dialect: DialectAngular, end: len(text)}, sourcePosition, nil).parse(false)
	return &MarkupDocument{File: file, Text: text, Roots: roots}
}
