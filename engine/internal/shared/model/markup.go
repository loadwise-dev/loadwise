package model

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The types below are the element model of accessibility markup, here because the performance front-end rules read it
// as well as the accessibility rules. The template package declares its own copies until it aliases these.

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
	// ForwardsParentClick: this button stops bubbling and invokes the enclosing click action itself.
	ForwardsParentClick bool `json:"-"`
	// TwoWayBinding: a two-way binding (Vue `v-model`, Svelte `bind:value`) writes what the user types back into the
	// value.
	TwoWayBinding bool
	// HandlerText is the source of a JSX event handler's expression, "" for any other attribute.
	HandlerText string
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
	// RendersNativeButton: a component inside a click wrapper whose local declaration shows a plain `<button>`.
	RendersNativeButton bool `json:"-"`
	// FocusRepeatsClick: the click only sets state that its sole nested text field also sets on focus.
	FocusRepeatsClick bool
	// A class assigns this audio ref a source and switches between play and pause.
	PlaybackChoice bool `json:"-"`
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
	// SourcePath is where the file is read from, set when a rule may follow its imports; "" otherwise.
	SourcePath string
	// StandaloneHtml: the template parser identified standalone HTML markup.
	StandaloneHtml  bool
	ComponentStyles bool
	// ImageResponse marks a Next.js route whose only JSX is rendered to pixels.
	ImageResponse bool `json:"-"`
	// ScopedDisplay is nil when the TS leaves it undefined.
	ScopedDisplay *ScopedDisplay
	// Roots are the top-level elements; each element carries its children.
	Roots []*MarkupElement
	// Text is the text for content checks. Escaped Angular literals are decoded here, while positions refer to the
	// original source file.
	Text string

	// memo holds what rules derive from the whole document, so no rule reads all of it once per element.
	memo sync.Map
}

// Memo returns what build makes for the key, building it once per document. Rules may ask concurrently.
func (document *MarkupDocument) Memo(key any, build func() any) any {
	if cached, ok := document.memo.Load(key); ok {
		return cached.(func() any)()
	}
	once, _ := document.memo.LoadOrStore(key, sync.OnceValue(build))
	return once.(func() any)()
}

// FormContext is the form and label facts of one document.
type FormContext struct {
	// FormsByID maps a static form id to its element, or to nil when the id is repeated (the TS `undefined`).
	FormsByID *jskit.Map[string, *MarkupElement]
	// Ancestors are the enclosing elements, outermost first.
	Ancestors []*MarkupElement
	// LabelledIds excludes targets whose only labels are known to be empty.
	LabelledIds *jskit.Set[string]
	// HasStaticLabelFor records explicit targets even when the label supplies no name.
	HasStaticLabelFor bool
	// HasDynamicLabelFor: a label with a computed `for` may point at any control.
	HasDynamicLabelFor bool
	// HasOpaqueLabels: an opaque subtree may render a label with an out-of-line target.
	HasOpaqueLabels bool
}
