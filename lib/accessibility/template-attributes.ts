// Turns the attribute spellings of HTML, Vue, Svelte and Angular templates into the one name and value shape the
// rules read (see markup.ts).
import { validAttributeNames } from './aria-tables.js';
import { conditionalDirectiveNames, keyboardHandlerNames, serverTemplateMarker } from './markup.js';
import type { MarkupAttributeValue } from './markup.js';
import { decodeCharacterReferences } from './template-binding-scope.js';

export type TemplateDialect = 'html' | 'vue' | 'svelte' | 'angular';

/** What one written attribute means to the rules. */
type NormalizedAttribute =
  | {
      kind: 'attribute';
      name: string;
      value: MarkupAttributeValue;
      nonActivating?: true;
      capturePhase?: true;
      preventsDefault?: true;
      twoWayBinding?: true;
    }
  /** An apparent global undefined must be checked for shadowing after reading the component. */
  | { kind: 'svelte-undefined-click' }
  /** The attribute may supply attributes the source does not show (`v-bind="obj"`, `{...props}`). */
  | { kind: 'spread' }
  /** `v-if`, `*ngIf` and the like: the element may not render. */
  | { kind: 'conditional'; visibilityDirective?: 'v-show'; externalThen?: true }
  /** Directives such as `v-if` or `*ngIf` that are not HTML attributes at all. */
  | { kind: 'ignored' };

const spread: NormalizedAttribute = { kind: 'spread' };
const ignored: NormalizedAttribute = { kind: 'ignored' };
const conditional: NormalizedAttribute = { kind: 'conditional' };

const eventIgnoredPrefixes = ['class:', 'style:', 'transition:', 'in:', 'out:', 'animate:', 'let:'];
// Properties that fill the element at runtime. They stay in the model as dynamic attributes so a rule reading an
// element's literal text can tell the runtime content replaces it.
const angularContentProperties = new Set(['innerhtml', 'textcontent', 'innertext']);
const angularFormFieldPath = /^(?:[a-z_$][\w$]*\.)*([a-z_$][\w$]*)$/i;
const vueContentDirectives = new Set(['v-html', 'v-text']);
const alpineNonContentDirective = /^x-(?:data|transition|ref|id|cloak|ignore)(?:[.:]|$)/;
// Built-in directives that neither fill the element nor add attributes to it.
const vueBuiltInDirectives = new Set(['v-for', 'v-once', 'v-pre', 'v-cloak', 'v-memo', 'v-slot', 'v-is']);

function hasInterpolation(dialect: TemplateDialect, value: string): boolean {
  if (dialect === 'html') return serverTemplateMarker.test(value);
  if (dialect === 'svelte') return value.includes('{');
  return value.includes('{{');
}

// `@click.stop`, `(click)="$event.stopPropagation()"` or `on:click={(e) => e.stopPropagation()}` keeps a click inside
// a panel from reaching a backdrop. It does not activate the element but still allows a button to submit its form.
// Each whitespace run has one place to match, so a long run of spaces cannot make the test backtrack. The arrow
// parameter starts with a name or a parenthesis, never a space, for the same reason.
const propagationOnlyHandler =
  /^\s*(?:(?:\([\w$]*\)|[\w$]+)\s*=>\s*)?(?:\{\s*)?(?:[\w$]+\.(?:stopPropagation|preventDefault)\(\)\s*(?:;\s*)?)+(?:\}\s*)?$/;
// `@click="() => {}"` does nothing, so it is no more a way to activate the element than a propagation-only handler. A
// Svelte `on:click={…}` value keeps its closing brace, hence the optional second one.
const emptyHandler = /^\s*(?:(?:\([\w$]*\)|[\w$]+)\s*=>\s*)?\{\s*\}\s*$/;
// A preceding call can throw before the event is cancelled.
const cancelsFirst = /^[;\s]*\$event\.preventDefault\(\)\s*(?:;|$)/;
const nonActivatingClick: NormalizedAttribute = {
  kind: 'attribute',
  name: 'onclick',
  value: { kind: 'dynamic' },
  nonActivating: true,
};

function eventAttribute(
  event: string,
  rawValue: string | undefined,
  isBareAllowed: boolean,
  hasPreventModifier = false,
  alwaysListens = true,
): NormalizedAttribute {
  const isBare = rawValue === undefined || rawValue.trim() === '';
  const name = `on${event}`;
  const propagationOnly = rawValue !== undefined && propagationOnlyHandler.test(rawValue);
  const nonActivating =
    (isBare && isBareAllowed) || propagationOnly || (rawValue !== undefined && emptyHandler.test(rawValue));
  const preventsDefault =
    hasPreventModifier || (alwaysListens && rawValue !== undefined && cancelsFirst.test(rawValue));
  if (nonActivating && !preventsDefault) return event === 'click' && propagationOnly ? nonActivatingClick : ignored;
  return {
    kind: 'attribute',
    name,
    value: { kind: 'dynamic' },
    ...(nonActivating && { nonActivating: true }),
    ...(preventsDefault && { preventsDefault: true }),
  };
}

function dynamicAttribute(name: string): NormalizedAttribute {
  return { kind: 'attribute', name, value: { kind: 'dynamic' } };
}

const twoWayBoundValue: NormalizedAttribute = {
  kind: 'attribute',
  name: 'value',
  value: { kind: 'dynamic' },
  twoWayBinding: true,
};

function withoutModifiers(argument: string): string {
  return argument.split('.')[0] ?? argument;
}

function plainAttribute(
  dialect: TemplateDialect,
  name: string,
  rawValue: string | undefined,
  isBraced: boolean,
): NormalizedAttribute {
  if (isBraced || (rawValue !== undefined && hasInterpolation(dialect, rawValue))) return dynamicAttribute(name);
  const source = rawValue ?? '';
  // Decode literal values before comparing browser-recognized focus and input-type tokens.
  const needsDecoding = name === 'tabindex' || (dialect === 'html' && name === 'type');
  const text = needsDecoding && source.includes('&') ? decodeCharacterReferences(source) : source;
  return { kind: 'attribute', name, value: { kind: 'static', text } };
}

// The few directives the rules read: what fills the element at runtime, and whether it renders at all.
function keptDirective(name: string, rawValue: string | undefined): NormalizedAttribute | undefined {
  if (withoutModifiers(name) === 'v-show')
    return rawValue?.trim() === 'true' ? ignored : { kind: 'conditional', visibilityDirective: 'v-show' };
  if (vueContentDirectives.has(name)) return dynamicAttribute(name);
  if (conditionalDirectiveNames.has(name)) return conditional;
  // A custom directive (`v-t`, `v-safe-html`) can set the element's text or attributes, so it stays in the model.
  const directive = withoutModifiers(name);
  return name.startsWith('v-') && !vueBuiltInDirectives.has(directive.split(':')[0])
    ? dynamicAttribute(directive)
    : undefined;
}

// Vue applies modifiers in the order written, and a guard (`.self`, `.ctrl`, `.exact`, `.left`, a key name) returns
// before the rest run, so `@click.ctrl.prevent` lets a plain click through. These modifiers never skip the handler.
const vueNonGuardModifiers = new Set(['stop', 'capture', 'native']);
const vuePreventModifier = 'prevent';

/** True when `.prevent` runs on every event: no guard modifier is written before it. */
function vuePreventsFirst(modifiers: readonly string[]): boolean {
  if (modifiers.includes('once') || modifiers.includes('passive')) return false;
  const preventIndex = modifiers.indexOf(vuePreventModifier);
  return (
    preventIndex !== -1 && modifiers.slice(0, preventIndex).every((modifier) => vueNonGuardModifiers.has(modifier))
  );
}

function vueCapturePhase(
  event: string,
  modifiers: readonly string[],
  normalized: NormalizedAttribute,
): NormalizedAttribute {
  if (
    event === 'click' &&
    modifiers.includes('capture') &&
    normalized.kind === 'attribute' &&
    normalized.name === 'onclick'
  )
    return { ...normalized, capturePhase: true };
  return normalized;
}

function vueEventAttribute(eventName: string, rawValue: string | undefined): NormalizedAttribute {
  const [event, ...modifiers] = eventName.split('.');
  if (event === 'click' && !modifiers.length && rawValue) {
    const focusTarget = /^([a-zA-Z_$][\w$]*)\??\.focus\(\);?$/.exec(rawValue.trim())?.[1];
    if (focusTarget) return { kind: 'attribute', name: 'onclick', value: { kind: 'dynamic', focusTarget } };
  }
  const preventsDefault = vuePreventsFirst(modifiers);
  if (event === 'click' && !rawValue?.trim() && modifiers.includes('stop') && !preventsDefault)
    return vueCapturePhase(event, modifiers, nonActivatingClick);
  return vueCapturePhase(
    event,
    modifiers,
    event.startsWith('[')
      ? ignored
      : eventAttribute(
          event,
          rawValue,
          true,
          preventsDefault,
          modifiers.every((modifier) => vueNonGuardModifiers.has(modifier)),
        ),
  );
}

function vueAttribute(
  name: string,
  rawValue: string | undefined,
  plain: () => NormalizedAttribute,
): NormalizedAttribute {
  if (name === 'v-bind' || name === 'v-on') return spread;
  const boundName = name.startsWith(':') ? name.slice(1) : name.startsWith('v-bind:') ? name.slice(7) : undefined;
  if (boundName !== undefined) {
    const argument = withoutModifiers(boundName);
    return argument.startsWith('[') ? spread : dynamicAttribute(argument);
  }
  const eventName = name.startsWith('@') ? name.slice(1) : name.startsWith('v-on:') ? name.slice(5) : undefined;
  if (eventName !== undefined) return vueEventAttribute(eventName, rawValue);
  if (name === 'v-model' || name.startsWith('v-model.')) return twoWayBoundValue;
  if (name.startsWith('v-model:')) return dynamicAttribute(withoutModifiers(name.slice(8)));
  if (name.startsWith('v-') || name.startsWith('#')) return keptDirective(name, rawValue) ?? ignored;
  return plain();
}

// `[ariaLabel]` and `[htmlFor]` are DOM property names; rules compare attribute names. An `aria…` input that is no
// ARIA property (RouterLink's `[ariaCurrentWhenActive]`) keeps its property name, so it never reaches the aria- check.
function propertyToAttributeName(property: string): string {
  if (property === 'htmlfor') return 'for';
  if (property === 'classname') return 'class';
  if (!property.startsWith('aria') || property.includes('-')) return property;
  const attributeName = `aria-${property.slice(4)}`;
  return validAttributeNames.has(attributeName) ? attributeName : property;
}

function angularProperty(inner: string, rawValue: string | undefined): NormalizedAttribute {
  if (inner === 'formfield' || inner === 'formcontrol') {
    const boundField = rawValue && angularFormFieldPath.exec(rawValue.trim())?.[1];
    if (boundField) return { kind: 'attribute', name: inner, value: { kind: 'dynamic', boundField } };
  }
  if (inner.startsWith('attr.')) return dynamicAttribute(inner.slice(5));
  if (inner === 'style.display' || inner === 'style.visibility') return dynamicAttribute('style');
  if (inner.startsWith('class.') || inner.startsWith('style.') || inner.startsWith('@')) return ignored;
  if (angularContentProperties.has(inner)) return dynamicAttribute(inner);
  return dynamicAttribute(propertyToAttributeName(inner));
}

function angularAttribute(
  name: string,
  rawValue: string | undefined,
  plain: () => NormalizedAttribute,
): NormalizedAttribute {
  if (name === '*ngif' && rawValue && /(?:[;,]|\s)then(?:\s|:)/.test(rawValue))
    return { kind: 'conditional', externalThen: true };
  if (name.startsWith('[(')) {
    if (!name.endsWith(')]') || name === '[(ngmodel)]') return ignored;
    const property = name.slice(2, -2);
    return property === 'value' ? twoWayBoundValue : dynamicAttribute(propertyToAttributeName(property));
  }
  if (name.startsWith('[') && name.endsWith(']')) return angularProperty(name.slice(1, -1), rawValue);
  if (name.startsWith('(') && name.endsWith(')')) {
    const event = withoutModifiers(name.slice(1, -1));
    return event.startsWith('@') ? ignored : eventAttribute(event, rawValue, true);
  }
  if (conditionalDirectiveNames.has(name)) return conditional;
  if (name.startsWith('*') || name.startsWith('#') || name.startsWith('@')) return ignored;
  return plain();
}

const firstArrowCancellation = /^(?:\(\s*([\w$]+)\s*\)|([\w$]+))\s*=>\s*\{\s*([\w$]+)\.preventDefault\(\)\s*(?:;|})/;

function svelteClick(rawValue: string | undefined): NormalizedAttribute {
  const value = rawValue?.trim();
  if (!value || value === 'null') return ignored;
  if (value === 'undefined') return { kind: 'svelte-undefined-click' };
  if (!propagationOnlyHandler.test(value) && !emptyHandler.test(value)) {
    const cancellation = firstArrowCancellation.exec(value);
    if (cancellation && (cancellation[1] ?? cancellation[2]) === cancellation[3])
      return { kind: 'attribute', name: 'onclick', value: { kind: 'dynamic' }, preventsDefault: true };
    return dynamicAttribute('onclick');
  }
  const parameter = /^(?:\(([\w$]+)\)|([\w$]+))\s*=>/.exec(value);
  const event = parameter?.[1] ?? parameter?.[2];
  for (const [, receiver] of value.matchAll(/(?<![\w$])([\w$]+)\.preventDefault\(\)/g)) {
    if (receiver === event) return ignored;
  }
  return nonActivatingClick;
}

// Svelte wraps preventDefault in self and trusted guards regardless of the written modifier order.
// A child click or a synthetic click can therefore bypass cancellation.
const svelteConditionalCancellation = new Set(['once', 'passive', 'self', 'trusted']);

function svelteAttribute(
  name: string,
  rawValue: string | undefined,
  isBraced: boolean,
  plain: () => NormalizedAttribute,
): NormalizedAttribute {
  // A bare `on:click` forwards the event to the component's parent, which makes the element clickable all the same.
  if (name.startsWith('on:')) {
    const [event, ...modifiers] = name.slice(3).split('|');
    const alwaysListens = !modifiers.some((modifier) => svelteConditionalCancellation.has(modifier));
    return eventAttribute(event, rawValue, false, alwaysListens && modifiers.includes('preventdefault'), alwaysListens);
  }
  if (name === 'onclick' && isBraced) return svelteClick(rawValue);
  if (keyboardHandlerNames.has(name) && isBraced && rawValue && emptyHandler.test(rawValue)) return ignored;
  const value = rawValue?.trim();
  if (name === 'tabindex' && isBraced && value && /^[+-]?(?:0|[1-9]\d*)$/.test(value))
    return { kind: 'attribute', name, value: { kind: 'static', text: value } };
  if (name.startsWith('bind:')) {
    const bound = name.slice(5);
    if (bound === 'value') return twoWayBoundValue;
    return bound === 'this' ? ignored : dynamicAttribute(bound);
  }
  // An action (`use:tooltip`) runs on the element and can set its text or attributes.
  if (name.startsWith('use:')) return dynamicAttribute(name);
  if (eventIgnoredPrefixes.some((prefix) => name.startsWith(prefix))) return ignored;
  return plain();
}

// A plain .html file can still hold Angular, Vue or Alpine bindings (`[alt]`, `:alt`, `x-bind:alt`); reading them
// with the framework rules avoids reporting an attribute that is only spelled differently.
function htmlAttribute(
  name: string,
  rawValue: string | undefined,
  plain: () => NormalizedAttribute,
): NormalizedAttribute {
  if (name.startsWith('[') || name.startsWith('(') || name.startsWith('*'))
    return angularAttribute(name, rawValue, plain);
  if (name.startsWith(':') || name.startsWith('@') || name.startsWith('v-')) return vueAttribute(name, rawValue, plain);
  // Alpine state and transition directives cannot supply a name like an unknown Vue directive can.
  if (alpineNonContentDirective.test(name)) return dynamicAttribute(name);
  if (name.startsWith('x-')) return vueAttribute(`v-${name.slice(2)}`, rawValue, plain);
  if (name === 'onclick') return nativeClickAttribute(rawValue, plain());
  return plain();
}

// A native handler stays in the model, because other rules read any inline handler as page scripting, but a blank or
// empty one, or one that only stops propagation, does not make the element activatable, as in the framework dialects.
function nativeClickAttribute(rawValue: string | undefined, kept: NormalizedAttribute): NormalizedAttribute {
  if (kept.kind === 'attribute' && rawValue && /^\s*event\.preventDefault\(\)\s*(?:;|$)/.test(rawValue))
    return { ...kept, preventsDefault: true, ...(propagationOnlyHandler.test(rawValue) && { nonActivating: true }) };
  const handler = eventAttribute('click', rawValue, true);
  const nonActivating = handler.kind === 'ignored' || (handler.kind === 'attribute' && handler.nonActivating);
  return nonActivating && kept.kind === 'attribute' ? { ...kept, nonActivating: true } : kept;
}

/**
 * `rawValue` is the text between the quotes (undefined when the attribute has no value); `isBraced` marks a Svelte
 * `name={expr}` value.
 */
function normalizeAttribute(
  dialect: TemplateDialect,
  rawName: string,
  rawValue: string | undefined,
  isBraced: boolean,
): NormalizedAttribute {
  const name = rawName.toLowerCase();
  const plain = () => plainAttribute(dialect, name, rawValue, isBraced);
  if (dialect === 'vue') return vueAttribute(name, rawValue, plain);
  if (dialect === 'angular') return angularAttribute(name, rawValue, plain);
  if (dialect === 'svelte') return svelteAttribute(name, rawValue, isBraced, plain);
  return htmlAttribute(name, rawValue, plain);
}

export { normalizeAttribute };
