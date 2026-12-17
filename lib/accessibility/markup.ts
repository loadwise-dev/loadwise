// The element model the accessibility rules read. JSX and markup templates are both translated into it, so each rule is
// written once and applies to React, Vue, Svelte, Angular and plain HTML alike.

/** An attribute value as far as the source shows it. */
export type MarkupAttributeValue =
  /**
   * A literal string, or no value at all (`<input disabled>` gives the empty string). A JSX string or number literal
   * in braces (`tabIndex={1}`, `alt={"Logo"}`) counts as static too.
   */
  | { kind: 'static'; text: string }
  /** Final field of a direct Angular form binding (boundField) or JSX value expression (valueField). */
  | { kind: 'dynamic'; boundField?: string; valueField?: string; focusTarget?: string };

export interface MarkupAttribute {
  /**
   * The HTML attribute name in lower case, so rules compare one spelling. JSX props map to their HTML names
   * (`htmlFor` gives `for`, `className` gives `class`, `tabIndex` gives `tabindex`), and framework bindings are
   * unwrapped: Vue `:alt` / `v-bind:alt`, Angular `[alt]` / `[attr.alt]` and Svelte `alt={x}` all give `alt`. Event
   * bindings become `on<event>` without modifiers: JSX `onClick`, Vue `@click.prevent` / `v-on:click`, Angular
   * `(click)` and Svelte `on:click` all give `onclick`, and Angular `(keydown.enter)` gives `onkeydown`.
   */
  name: string;
  value: MarkupAttributeValue;
  /** A handler can receive the click without providing an activation action. */
  nonActivating?: true;
  /** The handler runs in the capture phase (`onClickCapture`), so it observes clicks on descendants. */
  capturePhase?: true;
  /**
   * The handler always cancels the default action as well (`event.preventDefault()` as a top-level statement, Vue
   * `.prevent`, Svelte `|preventDefault`), so a click does not submit the button's form.
   */
  preventsDefault?: true;
  /** A two-way binding (Vue `v-model`, Svelte `bind:value`) writes what the user types back into the value. */
  twoWayBinding?: true;
  /** 1-based position of the attribute name, for findings and fixes. */
  line: number;
  column: number;
}

export interface MarkupElement {
  /**
   * The tag name. Lower case for intrinsic HTML elements (`img`, `button`); as written for components (`Image`,
   * `Foo.Bar`, `my-widget`), which rules skip unless they know the component.
   */
  tagName: string;
  /** True for lower-case tags without a dot or dash: the elements whose semantics the rules know. */
  isIntrinsic: boolean;
  attributes: readonly MarkupAttribute[];
  /**
   * True when an attribute spread (`{...props}`, `v-bind="obj"`, `{...$$restProps}`) may supply attributes the source
   * does not show; rules that report a missing attribute stay silent then.
   */
  hasSpreadAttributes: boolean;
  /**
   * Direct literal text recognized by the parser, such as link, title or caption text. Undefined when there is nested
   * markup, an expression or an interpolation.
   */
  staticText?: string;
  /**
   * True if the parser saw no direct text or expression that could name this button, or this `<i>` or `<span>` that may
   * be an icon inside one.
   */
  hasOnlyElementChildren?: true;
  /**
   * True when the element may not render, such as inside a template directive, JSX branch, or runtime callback.
   * Rules that compare elements in order cannot compare two that may exclude each other.
   */
  isConditional?: boolean;
  /** JSX passed to a native element as a prop is scanned, but does not provide rendered child text. */
  isNativePropValue?: true;
  /**
   * A conditional element that, whenever it renders, renders as the source shows: a JSX branch or list callback such
   * as `items.map(...)`, or any conditional template markup. Not set for a JSX element passed as a prop, a render slot
   * or a function child, which the receiving component may fill in.
   */
  rendersAsWritten?: true;
  /** An enclosing Vue element or this element has v-pre, so Vue does not compile its directives. */
  vuePre?: boolean;
  /** A local JSX wrapper proven to render its children once, unchanged, in a native container. */
  passesChildrenThrough?: true;
  /** The sole JSX child whose callback clears the same visual state as the wrapper. */
  repeatedStateChild?: MarkupElement;
  /** The click only sets state that its sole nested text field also sets on focus. */
  focusRepeatsClick?: true;
  /** The subtree can render a label whose target is not statically known. */
  mayContainLabels?: boolean;
  /** Template-local variable names in scope on this element (e.g. `{#each}`, `{@const}`, `v-for`). */
  scopedNames?: ReadonlySet<string>;
  /** The direct and nested children, in source order. */
  children: readonly MarkupElement[];
  /** 1-based position of the opening `<`. */
  line: number;
  column: number;
}

/** One file's elements, with the file path findings use. */
export interface MarkupDocument {
  file: string;
  /** The template parser identified standalone HTML markup. */
  standaloneHtml?: boolean;
  componentStyles?: boolean;
  /** Static hiding rules and potential overrides in a flat scoped Vue style block. */
  scopedDisplay?: { hidden: ReadonlySet<string>; overrides: ReadonlySet<string> };
  /** The top-level elements; each element carries its children. */
  roots: readonly MarkupElement[];
  /** Text for content checks. Escaped Angular literals are decoded here, while positions refer to the original source file. */
  text: string;
}

export interface RawHtmlBinding {
  expression: string | undefined;
  line: number;
  column: number;
  scopes: readonly ReadonlySet<string>[];
}

export interface TemplateObservers {
  /** Opt into receiving the parsed prefix when the expression budget runs out. Other callers reject partial trees. */
  onBudgetExceeded?: (reason: string) => void;
  vueLoopScope?: (element: MarkupElement, ancestors: readonly ReadonlySet<string>[]) => void;
  rawHtml?: (binding: RawHtmlBinding) => void;
  script?: (source: string, attributes: readonly MarkupAttribute[], start: number, end: number) => void;
  attribute?: (name: string, start: number, end: number, tagName?: string) => void;
  /** Each Svelte `{...}` tag in markup text, such as `{#each items as item (item.id)}`, with its offsets. */
  svelteTag?: (tag: { content: string; start: number; end: number }) => void;
}

/** Lower-case tag names without a dot or dash: the elements whose semantics the rules know. */
const intrinsicTagPattern = /^[a-z][a-z0-9]*$/;
const keyboardHandlerNames: ReadonlySet<string> = new Set(['onkeydown', 'onkeyup', 'onkeypress']);

// Server-side template markers an .html file can carry: Jinja/Liquid/Handlebars/Go `{{ }}`, `{% %}`, `{# #}`, EJS/ERB
// `<% %>` and PHP `<?`. A value holding one is computed before the browser sees it, and a file holding one may be
// assembled from other templates. `{#` is included for both uses: a Jinja comment marks a Jinja file, and staying
// silent on a file that might pull its labels from elsewhere is the cheaper mistake.
const serverTemplateMarker = /\{\{|\{%|\{#|<%|<\?/;

// Directives, in lower case, that decide whether an element renders.
const conditionalDirectiveNames: ReadonlySet<string> = new Set([
  'v-if',
  'v-else',
  'v-else-if',
  'v-show',
  '*ngif',
  '*ngswitchcase',
  '*ngswitchdefault',
]);

function attributeNamed(element: MarkupElement, name: string): MarkupAttribute | undefined {
  return element.attributes.find((attribute) => attribute.name === name);
}

function staticAttributeText(element: MarkupElement, name: string): string | undefined {
  const attribute = attributeNamed(element, name);
  return attribute?.value.kind === 'static' ? attribute.value.text : undefined;
}

function isOpaqueWrapper(element: MarkupElement): boolean {
  return !element.isIntrinsic && !element.passesChildrenThrough;
}

/** Every element of the document, parents before their children. */
function* walkElements(roots: readonly MarkupElement[]): Generator<MarkupElement> {
  for (const element of roots) {
    yield element;
    yield* walkElements(element.children);
  }
}

export {
  attributeNamed,
  conditionalDirectiveNames,
  intrinsicTagPattern,
  isOpaqueWrapper,
  keyboardHandlerNames,
  serverTemplateMarker,
  staticAttributeText,
  walkElements,
};
