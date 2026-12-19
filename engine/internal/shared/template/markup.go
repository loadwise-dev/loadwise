// Port of lib/accessibility/markup.ts.
// The element model the accessibility rules read. JSX and markup templates are both translated into it, so each rule is
// written once and applies to React, Vue, Svelte, Angular and plain HTML alike.
package template

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

// TODO(H-model): MarkupAttribute, MarkupAttributeValue, MarkupElement and MarkupDocument are hoisted types owned by
// this unit; they are declared here until H-model declares them in the model package.

// MarkupAttributeValueKind is the `kind` discriminant of MarkupAttributeValue.
type MarkupAttributeValueKind string

const (
	MarkupValueStatic  MarkupAttributeValueKind = "static"
	MarkupValueDynamic MarkupAttributeValueKind = "dynamic"
)

// MarkupAttributeValue is an attribute value as far as the source shows it.
//
// Static: a literal string, or no value at all (`<input disabled>` gives the empty string). A JSX string or number
// literal in braces (`tabIndex={1}`, `alt={"Logo"}`) counts as static too. Dynamic: BoundField is the final field of a
// direct Angular form binding, ValueField of a JSX value expression; "" stands for the TS `undefined`.
type MarkupAttributeValue struct {
	Kind        MarkupAttributeValueKind
	Text        string
	BoundField  string
	ValueField  string
	FocusTarget string
}

// MarkupAttribute is one attribute of an element. The parser keeps attributes by pointer because the Svelte
// undefined-click bookkeeping compares attribute identity.
type MarkupAttribute struct {
	// Name is the HTML attribute name in lower case, so rules compare one spelling. JSX props map to their HTML names
	// (`htmlFor` gives `for`, `className` gives `class`, `tabIndex` gives `tabindex`), and framework bindings are
	// unwrapped: Vue `:alt` / `v-bind:alt`, Angular `[alt]` / `[attr.alt]` and Svelte `alt={x}` all give `alt`. Event
	// bindings become `on<event>` without modifiers: JSX `onClick`, Vue `@click.prevent` / `v-on:click`, Angular
	// `(click)` and Svelte `on:click` all give `onclick`, and Angular `(keydown.enter)` gives `onkeydown`.
	Name  string
	Value MarkupAttributeValue
	// NonActivating: a handler can receive the click without providing an activation action.
	NonActivating bool
	// CapturePhase: the handler runs in the capture phase (`onClickCapture`), so it observes clicks on descendants.
	CapturePhase bool
	// PreventsDefault: the handler always cancels the default action as well (`event.preventDefault()` as a top-level
	// statement, Vue `.prevent`, Svelte `|preventDefault`), so a click does not submit the button's form.
	PreventsDefault bool
	// TwoWayBinding: a two-way binding (Vue `v-model`, Svelte `bind:value`) writes what the user types back into the
	// value.
	TwoWayBinding bool
	// Line and Column are the 1-based position of the attribute name, for findings and fixes.
	Line   int
	Column int
}

// MarkupElement is one element of the model.
type MarkupElement struct {
	// TagName is lower case for intrinsic HTML elements (`img`, `button`); as written for components (`Image`,
	// `Foo.Bar`, `my-widget`), which rules skip unless they know the component.
	TagName string
	// IsIntrinsic is true for lower-case tags without a dot or dash: the elements whose semantics the rules know.
	IsIntrinsic bool
	Attributes  []*MarkupAttribute
	// HasSpreadAttributes is true when an attribute spread (`{...props}`, `v-bind="obj"`, `{...$$restProps}`) may
	// supply attributes the source does not show; rules that report a missing attribute stay silent then.
	HasSpreadAttributes bool
	// StaticText is the direct literal text recognized by the parser, such as link, title or caption text. nil when
	// there is nested markup, an expression or an interpolation.
	StaticText *string
	// HasOnlyElementChildren is true if the parser saw no direct text or expression that could name this button, or
	// this `<i>` or `<span>` that may be an icon inside one.
	HasOnlyElementChildren bool
	// IsConditional is true when the element may not render, such as inside a template directive, JSX branch, or
	// runtime callback. Rules that compare elements in order cannot compare two that may exclude each other.
	IsConditional bool
	// IsNativePropValue: JSX passed to a native element as a prop is scanned, but does not provide rendered child text.
	IsNativePropValue bool
	// RendersAsWritten is set on a conditional element that, whenever it renders, renders as the source shows: a JSX
	// branch or list callback such as `items.map(...)`, or any conditional template markup. Not set for a JSX element
	// passed as a prop, a render slot or a function child, which the receiving component may fill in.
	RendersAsWritten bool
	// VuePre: an enclosing Vue element or this element has v-pre, so Vue does not compile its directives.
	VuePre bool
	// PassesChildrenThrough: a local JSX wrapper proven to render its children once, unchanged, in a native container.
	PassesChildrenThrough bool
	// RepeatedStateChild is the sole JSX child whose callback clears the same visual state as the wrapper.
	RepeatedStateChild *MarkupElement
	// FocusRepeatsClick: the click only sets state that its sole nested text field also sets on focus.
	FocusRepeatsClick bool
	// MayContainLabels: the subtree can render a label whose target is not statically known.
	MayContainLabels bool
	// ScopedNames are the template-local variable names in scope on this element (e.g. `{#each}`, `{@const}`,
	// `v-for`); nil when the TS leaves the field undefined.
	ScopedNames *jskit.Set[string]
	// Children are the direct and nested children, in source order.
	Children []*MarkupElement
	// Line and Column are the 1-based position of the opening `<`.
	Line   int
	Column int
}

// ScopedDisplay holds the static hiding rules and potential overrides in a flat scoped Vue style block.
type ScopedDisplay struct {
	Hidden    *jskit.Set[string]
	Overrides *jskit.Set[string]
}

// MarkupDocument is one file's elements, with the file path findings use.
type MarkupDocument struct {
	File string
	// StandaloneHtml: the template parser identified standalone HTML markup.
	StandaloneHtml  bool
	ComponentStyles bool
	// ScopedDisplay is nil when the TS leaves it undefined.
	ScopedDisplay *ScopedDisplay
	// Roots are the top-level elements; each element carries its children.
	Roots []*MarkupElement
	// Text is the text for content checks. Escaped Angular literals are decoded here, while positions refer to the
	// original source file.
	Text string
}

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

// WalkElements is walkElements: every element of the document, parents before their children.
func WalkElements(roots []*MarkupElement) []*MarkupElement {
	var elements []*MarkupElement
	var walk func(level []*MarkupElement)
	walk = func(level []*MarkupElement) {
		for _, element := range level {
			elements = append(elements, element)
			walk(element.Children)
		}
	}
	walk(roots)
	return elements
}
