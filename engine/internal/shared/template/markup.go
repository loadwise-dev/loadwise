// The element model the accessibility rules read. JSX and markup templates are both translated into it, so each rule is
// written once and applies to React, Vue, Svelte, Angular and plain HTML alike.
package template

import (
	"iter"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

type MarkupAttributeValueKind = model.MarkupAttributeValueKind
type MarkupAttributeValue = model.MarkupAttributeValue
type MarkupAttribute = model.MarkupAttribute
type MarkupElement = model.MarkupElement
type ScopedDisplay = model.ScopedDisplay
type MarkupDocument = model.MarkupDocument

const (
	MarkupValueStatic  = model.MarkupValueStatic
	MarkupValueDynamic = model.MarkupValueDynamic
)

// RawHtmlBinding is one raw-HTML binding a template holds.
type RawHtmlBinding struct {
	// Expression is nil when the TS value is undefined.
	Expression *string
	Line       int
	Column     int
	Scopes     []*jskit.Set[string]
}

// SvelteTag is one Svelte `{...}` tag in markup text, such as `{#each items as item (item.id)}`, with its offsets.
type SvelteTag struct {
	Content string
	Start   int
	End     int
}

// TemplateObservers are the callbacks a caller can supply while a region is parsed. A nil function is an absent
// observer.
type TemplateObservers struct {
	// OnBudgetExceeded opts into receiving the parsed prefix when the expression budget runs out. Other callers reject
	// partial trees.
	OnBudgetExceeded func(reason string)
	VueLoopScope     func(element *MarkupElement, ancestors []*jskit.Set[string])
	RawHtml          func(binding RawHtmlBinding)
	Script           func(source string, attributes []*MarkupAttribute, start int, end int)
	// Attribute gets tagName "" where the TS passes undefined.
	Attribute func(name string, start int, end int, tagName string)
	SvelteTag func(tag SvelteTag)
}

// IntrinsicTagPattern matches lower-case tag names without a dot or dash: the elements whose semantics the rules know.
var IntrinsicTagPattern = jsre.MustCompile(`^[a-z][a-z0-9]*$`, "")

// KeyboardHandlerNames are the keyboard handler attribute names.
var KeyboardHandlerNames = jskit.NewSet("onkeydown", "onkeyup", "onkeypress")

// ServerTemplateMarker matches the server-side template markers an .html file can carry: Jinja/Liquid/Handlebars/Go
// `{{ }}`, `{% %}`, `{# #}`, EJS/ERB `<% %>` and PHP `<?`. A value holding one is computed before the browser sees it,
// and a file holding one may be assembled from other templates. `{#` is included for both uses: a Jinja comment marks
// a Jinja file, and staying silent on a file that might pull its labels from elsewhere is the cheaper mistake.
var ServerTemplateMarker = jsre.MustCompile(`\{\{|\{%|\{#|<%|<\?`, "")

// conditionalDirectiveNames, in lower case, decide whether an element renders.
var conditionalDirectiveNames = jskit.NewSet(
	"v-if",
	"v-else",
	"v-else-if",
	"v-show",
	"*ngif",
	"*ngswitchcase",
	"*ngswitchdefault",
)

// isIntrinsicTagName is IntrinsicTagPattern.test for a tag name, without the regular expression.
func isIntrinsicTagName(tagName string) bool {
	if tagName == "" || tagName[0] < 'a' || tagName[0] > 'z' {
		return false
	}
	for index := 1; index < len(tagName); index++ {
		character := tagName[index]
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

// AttributeNamed is attributeNamed.
func AttributeNamed(element *MarkupElement, name string) *MarkupAttribute {
	for _, attribute := range element.Attributes {
		if attribute.Name == name {
			return attribute
		}
	}
	return nil
}

// StaticAttributeText is staticAttributeText; the second result is false where the TS returns undefined.
func StaticAttributeText(element *MarkupElement, name string) (string, bool) {
	attribute := AttributeNamed(element, name)
	if attribute != nil && attribute.Value.Kind == MarkupValueStatic {
		return attribute.Value.Text, true
	}
	return "", false
}

// IsOpaqueWrapper is isOpaqueWrapper.
func IsOpaqueWrapper(element *MarkupElement) bool {
	return !element.IsIntrinsic && !element.PassesChildrenThrough
}

// Elements visits parents before their children in source order. A rule can stop at the
// first match without flattening the rest of a large document.
func Elements(roots []*MarkupElement) iter.Seq[*MarkupElement] {
	return func(yield func(*MarkupElement) bool) {
		visitElements(roots, yield)
	}
}

func visitElements(level []*MarkupElement, yield func(*MarkupElement) bool) bool {
	for _, element := range level {
		if !yield(element) || !visitElements(element.Children, yield) {
			return false
		}
	}
	return true
}

// WalkElements returns an independent slice that callers can sort or filter in place.
func WalkElements(roots []*MarkupElement) []*MarkupElement {
	return slices.Collect(Elements(roots))
}
