// Template tracking fixes and their preview helpers (the detection helpers are unexported in
// rules/perf/frontendfrontend).
package frontend

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	stableIdentityNote = "Confirm this item identifier is unique and remains stable when the list is refreshed."
	attributeWindow    = 100
	attributeNameStop  = "\"'<>/="
	unquotedValueStop  = "\"'=<>`"
)

var (
	trackingMember             = jsre.MustCompile(`^([$\w]+)\.([$A-Z_a-z][$\w]*)$`, "")
	vueAliasPattern            = jsre.MustCompile(`^\s*(?:\(\s*([$A-Z_a-z][$\w]*)(?:\s*,\s*[$A-Z_a-z][$\w]*){0,2}\s*\)|([$A-Z_a-z][$\w]*))\s+(?:in|of)\s+\S`, "")
	angularAliasPattern        = jsre.MustCompile(`^\s*let\s+([$A-Z_a-z][$\w]*)\s+of\s+([$A-Z_a-z][$\w]*)(?=\s*(?:;|$))`, "")
	vueIdBindings              = map[string]bool{":id": true, "v-bind:id": true}
	angularAttributeIdBindings = map[string]bool{"[attr.id]": true}
	angularIdBindings          = map[string]bool{"[id]": true, "[attr.id]": true}
	keyAttributePattern        = jsre.MustCompile(`^(?::|v-bind:)key(?:\.|$)`, "")
	spreadBindingPattern       = jsre.MustCompile(`^v-bind(?:\.|$)|^(?::|v-bind:)\[`, "")
	angularDeclarationsPattern = jsre.MustCompile(`(?:\b(?:as|let)\s+|(?:^|\s)(?:#|ref-|let-)|@for\s*\(\s*)([$A-Z_a-z][$\w]*)`, "g")
	encodedIdentifiersPattern  = jsre.MustCompile(`&#(?:\d|x[\da-f])|&(?:Tab|NewLine|num|dollar|lowbar|UnderBar);`, "i")
	trailingSemicolonPattern   = jsre.MustCompile(`;\s*$`, "")
	identifierTokenPattern     = jsre.MustCompile(`[$A-Z_a-z][$\w]*`, "g")
)

type markupAttr struct {
	name     string
	value    string
	hasValue bool
	start    int
	end      int
}

type trackingIdentity struct {
	binding  string
	property string
}

type vuePreview struct {
	binding string
	end     int // byte offset
}

type vueLoopEntry struct {
	line    int
	column  int
	preview *vuePreview
}

type angularCandidate struct {
	list      string
	property  string
	end       int // UTF-16 offset
	separator string
}

func isWordByte(ch byte) bool {
	return ch == '_' || (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func skipWS(text string, pos int) int {
	for pos < len(text) {
		r, size := utf8.DecodeRuneInString(text[pos:])
		if !jskit.IsWhitespace(r) {
			break
		}
		pos += size
	}
	return pos
}

func skipUntil(text string, pos int, stops string) int {
	for pos < len(text) {
		r, size := utf8.DecodeRuneInString(text[pos:])
		if jskit.IsWhitespace(r) || (r < utf8.RuneSelf && strings.IndexByte(stops, byte(r)) != -1) {
			break
		}
		pos += size
	}
	return pos
}

func scanTag(text string, start int) int {
	if start < 0 || start >= len(text) || text[start] != '<' {
		return -1
	}
	pos := start + 1
	for pos < len(text) && (isWordByte(text[pos]) || text[pos] == ':' || text[pos] == '.' || text[pos] == '-') {
		pos++
	}
	if pos == start+1 {
		return -1
	}
	return pos
}

func scanAttr(text string, pos int) (markupAttr, bool) {
	nameStart := skipWS(text, pos)
	if nameStart == pos {
		return markupAttr{}, false
	}
	nameEnd := skipUntil(text, nameStart, attributeNameStop)
	if nameEnd == nameStart {
		return markupAttr{}, false
	}
	attr := markupAttr{name: text[nameStart:nameEnd], start: nameStart, end: nameEnd}
	assign := skipWS(text, nameEnd)
	if assign >= len(text) || text[assign] != '=' {
		return attr, true
	}
	valStart := skipWS(text, assign+1)
	if valStart >= len(text) {
		return attr, true
	}
	switch q := text[valStart]; q {
	case '"', '\'':
		closing := strings.IndexByte(text[valStart+1:], q)
		if closing == -1 {
			return attr, true
		}
		valEnd := valStart + 1 + closing
		attr.value = text[valStart+1 : valEnd]
		attr.hasValue = true
		attr.end = valEnd + 1
		return attr, true
	default:
		valEnd := skipUntil(text, valStart, unquotedValueStop)
		if valEnd == valStart {
			return attr, true
		}
		attr.value = text[valStart:valEnd]
		attr.hasValue = true
		attr.end = valEnd
		return attr, true
	}
}

func closesTag(text string, end int) bool {
	limit := min(end+attributeWindow, len(text))
	pos := skipWS(text, end)
	if pos < limit && text[pos] == '/' {
		pos++
	}
	return pos < limit && text[pos] == '>'
}

func trackingLineStarts(text string) []int {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		case '\n':
			starts = append(starts, i+1)
		}
	}
	return starts
}

func trackingElementStart(text string, el *template.MarkupElement, starts []int) int {
	ls := 0
	if el.Line-1 >= 0 && el.Line-1 < len(starts) {
		ls = min(starts[el.Line-1], len(text))
	}
	return ls + tsx.ByteOffset(text[ls:], el.Column-1)
}

func openingAttrs(doc *template.MarkupDocument, el *template.MarkupElement, starts []int) []markupAttr {
	text := doc.Text
	tagEnd := scanTag(text, trackingElementStart(text, el, starts))
	if tagEnd == -1 {
		return nil
	}
	var attrs []markupAttr
	pos := tagEnd
	for {
		a, ok := scanAttr(text, pos)
		if !ok {
			break
		}
		attrs = append(attrs, a)
		pos = a.end
	}
	end := tagEnd
	if len(attrs) > 0 {
		end = attrs[len(attrs)-1].end
	}
	if closesTag(text, end) {
		return attrs
	}
	return nil
}

func explicitTrackingIdentity(attrs []markupAttr, names map[string]bool, alias string) *trackingIdentity {
	if alias == "" {
		return nil
	}
	var ids []markupAttr
	for _, a := range attrs {
		if names[a.name] {
			ids = append(ids, a)
		}
	}
	if len(ids) != 1 || !ids[0].hasValue {
		return nil
	}
	binding := jskit.Trim(ids[0].value)
	if binding == "" {
		return nil
	}
	match := trackingMember.Exec(binding)
	if match == nil || match.Groups[1] != alias {
		return nil
	}
	return &trackingIdentity{binding: match.Groups[0], property: match.Groups[2]}
}

func locateAttr(text string, starts []int, firstLine, offset int) (int, int) {
	line := firstLine
	for line < len(starts) && starts[line] <= offset {
		line++
	}
	ls := 0
	if line-1 >= 0 && line-1 < len(starts) {
		ls = starts[line-1]
	}
	col := offset - ls + 1
	if ls <= offset && offset <= len(text) {
		col = tsx.UTF16Len(text[ls:offset]) + 1
	}
	return line, col
}

// vueTrackingIdentity is the id the items of a plain element's v-for bind, or nil.
func vueTrackingIdentity(el *template.MarkupElement, loop markupAttr, attrs []markupAttr) *trackingIdentity {
	if !loop.hasValue {
		return nil
	}
	match := vueAliasPattern.Exec(loop.value)
	if !el.IsIntrinsic || el.TagName == "template" || el.TagName == "component" || el.HasSpreadAttributes || match == nil {
		return nil
	}
	alias, hasAlias := match.Group(1)
	if !hasAlias {
		alias, _ = match.Group(2)
	}
	return explicitTrackingIdentity(attrs, vueIdBindings, alias)
}

func collectVueLoops(doc *template.MarkupDocument, elements []*template.MarkupElement, starts []int, parsed map[*template.MarkupElement][]markupAttr) []vueLoopEntry {
	var found []vueLoopEntry
	for _, el := range elements {
		if el.VuePre {
			continue
		}
		attrs, ok := parsed[el]
		if !ok {
			attrs = openingAttrs(doc, el, starts)
			parsed[el] = attrs
		}
		var loops []markupAttr
		hasKey := false
		mayBindKey := false
		for _, a := range attrs {
			if a.name == "v-for" {
				loops = append(loops, a)
			}
			if a.name == "key" || keyAttributePattern.Test(a.name) {
				hasKey = true
			}
			if spreadBindingPattern.Test(a.name) {
				mayBindKey = true
			}
		}
		if len(loops) == 1 && !hasKey && !mayBindKey {
			loop := loops[0]
			id := vueTrackingIdentity(el, loop, attrs)
			line, col := locateAttr(doc.Text, starts, el.Line, loop.start)
			var preview *vuePreview
			if id != nil {
				preview = &vuePreview{binding: id.binding, end: loop.end}
			}
			found = append(found, vueLoopEntry{line: line, column: col, preview: preview})
		}
		found = append(found, collectVueLoops(doc, el.Children, starts, parsed)...)
	}
	return found
}

func vueTrackingFix(input sitefix.Input) *sitefix.Result {
	if input.Finding == nil || input.File == nil || len(input.File.Text) > system.MaxComponentSourceBytes {
		return nil
	}
	file, ok := input.Finding.Get("file").(string)
	if !ok || file == "" {
		return nil
	}
	lineNum, ok := input.Finding.Get("line").(float64)
	if !ok {
		return nil
	}
	colNum, ok := input.Finding.Get("column").(float64)
	if !ok {
		return nil
	}
	text := input.File.Text
	doc := coreautofocustemplate.ReadVueTemplate(file, text, nil)
	if doc == nil {
		return nil
	}
	starts := trackingLineStarts(text)
	parsed := map[*template.MarkupElement][]markupAttr{}
	line := int(lineNum)
	col := int(colNum)
	for _, candidate := range collectVueLoops(doc, doc.Roots, starts, parsed) {
		if candidate.line == line && candidate.column == col {
			if candidate.preview == nil {
				return nil
			}
			return &sitefix.Result{
				Edits: []sitefix.Edit{{
					Start:   candidate.preview.end,
					End:     candidate.preview.end,
					NewText: ` :key="` + candidate.preview.binding + `"`,
				}},
				Note:           stableIdentityNote,
				RequiresReview: true,
				OmitWhyComment: true,
			}
		}
	}
	return nil
}

func angularTrackingCandidateOf(templateText, expression string) *angularCandidate {
	if encodedIdentifiersPattern.Test(templateText) {
		return nil
	}
	locals := map[string]bool{}
	for _, match := range angularDeclarationsPattern.All(templateText) {
		locals[match.Groups[1]] = true
	}
	doc := template.TemplateDocument("", templateText, template.DialectAngular, nil)
	starts := trackingLineStarts(templateText)
	var matches []angularCandidate
	for _, el := range template.WalkElements(doc.Roots) {
		attrs := openingAttrs(doc, el, starts)
		var loop *markupAttr
		for i := range attrs {
			if attrs[i].name == "*ngFor" {
				loop = &attrs[i]
				break
			}
		}
		if loop == nil || !loop.hasValue || loop.value == "" || jskit.Trim(loop.value) != expression {
			continue
		}
		alias := angularAliasPattern.Exec(loop.value)
		if alias == nil || locals[alias.Groups[2]] {
			continue
		}
		bindings := angularAttributeIdBindings
		if el.IsIntrinsic {
			bindings = angularIdBindings
		}
		id := explicitTrackingIdentity(attrs, bindings, alias.Groups[1])
		if id == nil {
			continue
		}
		sep := "; "
		if trailingSemicolonPattern.Test(loop.value) {
			sep = " "
		}
		matches = append(matches, angularCandidate{
			list:      alias.Groups[2],
			property:  id.property,
			end:       tsx.UTF16Len(doc.Text[:loop.end]) - 1,
			separator: sep,
		})
	}
	if len(matches) == 1 {
		return &matches[0]
	}
	return nil
}

func angularTrackingFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || input.Finding == nil {
		return nil
	}
	file, ok := input.Finding.Get("file").(string)
	if !ok || file == "" {
		return nil
	}
	evidence, ok := input.Finding.Get("angularTracking").(*jsv.Object)
	if !ok || evidence == nil {
		return nil
	}
	expression, ok := evidence.Get("expression").(string)
	if !ok {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	component := fixkit.Ancestor(input.Node, ast.IsClassDeclaration)
	if property == nil || component == nil {
		return nil
	}
	if heritage := component.AsClassDeclaration().HeritageClauses; heritage != nil && len(heritage.Nodes) > 0 {
		return nil
	}
	literal := property.Initializer()
	if !ast.IsStringLiteralLike(literal) {
		return nil
	}
	inlineStart := fixkit.Start(source, literal) + 1
	inlineEnd := literal.End() - 1
	if inlineStart < 0 || inlineStart > inlineEnd || inlineEnd > len(source.Text()) {
		return nil
	}
	templateText := source.Text()[inlineStart:inlineEnd]
	if templateText != literal.Text() {
		return nil
	}
	candidate := angularTrackingCandidateOf(templateText, expression)
	if candidate == nil {
		return nil
	}
	evEnd, ok := evidence.Get("end").(float64)
	if !ok || math.IsNaN(evEnd) || int(evEnd) != candidate.end {
		return nil
	}
	if list, _ := evidence.Get("list").(string); list != candidate.list {
		return nil
	}
	if prop, _ := evidence.Get("property").(string); prop != candidate.property {
		return nil
	}
	if sep, _ := evidence.Get("separator").(string); sep != candidate.separator {
		return nil
	}
	var listMember *ast.Node
	for _, member := range component.Members() {
		if ast.IsPropertyDeclaration(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == candidate.list {
			listMember = member
			break
		}
	}
	if listMember == nil {
		return nil
	}
	listProp := listMember.AsPropertyDeclaration()
	if listProp.Type == nil || listProp.QuestionToken() != nil {
		return nil
	}
	array := listProp.Type
	if ast.IsTypeOperatorNode(array) && array.AsTypeOperatorNode().Operator == ast.KindReadonlyKeyword {
		array = array.AsTypeOperatorNode().Type
	}
	if !ast.IsArrayTypeNode(array) {
		return nil
	}
	elemType := array.AsArrayTypeNode().ElementType
	if !ast.IsTypeLiteralNode(elemType) {
		return nil
	}
	var identity *ast.Node
	for _, member := range elemType.AsTypeLiteralNode().Members.Nodes {
		if member.Kind == ast.KindPropertySignature && ast.IsIdentifier(member.Name()) && member.Name().Text() == candidate.property {
			identity = member
			break
		}
	}
	if identity == nil {
		return nil
	}
	idSig := identity.AsPropertySignatureDeclaration()
	if idSig.QuestionToken() != nil || idSig.Type == nil {
		return nil
	}
	if idSig.Type.Kind != ast.KindStringKeyword && idSig.Type.Kind != ast.KindNumberKeyword {
		return nil
	}
	reserved := jskit.NewSet[string]()
	for _, match := range identifierTokenPattern.All(templateText) {
		reserved.Add(match.Groups[0])
	}
	for _, member := range component.Members() {
		if name, ok := coresyntaxast.StaticPropertyName(member.Name(), nil); ok {
			reserved.Add(name)
		} else if member.Name() != nil && ast.IsComputedPropertyName(member.Name()) {
			return nil
		}
	}
	method, ok := fixkit.FreshName(source, "trackListItem", reserved)
	if !ok {
		return nil
	}
	valueType := "string"
	if idSig.Type.Kind == ast.KindNumberKeyword {
		valueType = "number"
	}
	memberStart := component.End() - 1
	templateEnd := inlineStart + tsx.ByteOffset(templateText, candidate.end)
	templateEdit := sitefix.Edit{
		Start:   templateEnd,
		End:     templateEnd,
		NewText: candidate.separator + "trackBy: " + method,
	}
	methodEdit := sitefix.Edit{
		Start:   memberStart,
		End:     memberStart,
		NewText: "\n  " + method + "(_index: number, item: { readonly " + candidate.property + ": " + valueType + " }) {\n    return item." + candidate.property + ";\n  }\n",
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{templateEdit, methodEdit},
		Note:           stableIdentityNote,
		RequiresReview: true,
		OmitWhyComment: true,
	}
}
