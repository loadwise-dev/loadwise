import type { Finding } from '../shared/types.js';
import { attributeNamed, staticAttributeText } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';

function finding(
  document: MarkupDocument,
  at: { line: number; column: number },
  ruleId: string,
  message: string,
): Finding {
  return { file: document.file, line: at.line, column: at.column, ruleId, message };
}

function hasAttribute(element: MarkupElement, name: string): boolean {
  return attributeNamed(element, name) !== undefined;
}

function isStaticValue(element: MarkupElement, name: string, expected: string): boolean {
  return staticAttributeText(element, name)?.trim().toLowerCase() === expected;
}

// aria-hidden, even a computed one, takes the element out of what assistive technology reads.
function isHiddenFromAssistiveTechnology(element: MarkupElement): boolean {
  const hidden = attributeNamed(element, 'aria-hidden');
  return hidden !== undefined && (hidden.value.kind === 'dynamic' || hidden.value.text.trim().toLowerCase() === 'true');
}

function isPossiblyHidden(element: MarkupElement): boolean {
  return hasAttribute(element, 'hidden') || hasAttribute(element, 'v-show') || isHiddenFromAssistiveTechnology(element);
}

function maySupplyName(element: MarkupElement, name: string): boolean {
  const attribute = attributeNamed(element, name);
  return !!attribute && (attribute.value.kind === 'dynamic' || !!attribute.value.text.trim());
}

const contentSettingAttributes: readonly string[] = ['v-html', 'v-text', 'innerhtml', 'textcontent', 'innertext'];

// The element is certainly not shown or read: `hidden` and `aria-hidden="true"` written out. A computed one may be off,
// so it does not count here; isPossiblyHidden is the cautious reading. A style attribute can override `hidden`
// (display:block), so `hidden` alone is not conclusive on an element that has one.
function isCertainlyHidden(element: MarkupElement): boolean {
  const hiddenByAttribute = staticAttributeText(element, 'hidden') !== undefined && !hasAttribute(element, 'style');
  return hiddenByAttribute || isStaticValue(element, 'aria-hidden', 'true');
}

interface VisibilityDeclaration {
  hidden: boolean;
  important: boolean;
}

const cssWideValues = new Set(['initial', 'inherit', 'unset', 'revert', 'revert-layer', 'revert-rule']);

function inlineWinner(previous: VisibilityDeclaration | undefined, next: VisibilityDeclaration): VisibilityDeclaration {
  return previous?.important && !next.important ? previous : next;
}

function hasHiddenInlineStyle(
  element: MarkupElement,
  requiresPriority: boolean,
  target: 'self' | 'descendants' = 'self',
): boolean {
  const style = staticAttributeText(element, 'style');
  // Compound CSS values can contain semicolons. Only interpret simple literal declarations.
  if (!style || /[^\t\n\f\r a-z0-9_%#:;.,!-]/i.test(style)) return false;
  const styleAttributes = element.attributes.filter(({ name }) => /^style(?:$|[.:])/.test(name));
  if (styleAttributes.length !== 1) return false;

  let display: VisibilityDeclaration | undefined;
  let visibility: VisibilityDeclaration | undefined;
  for (const declaration of style.toLowerCase().split(';')) {
    const [rawProperty, rawValue, extra] = declaration.split(':');
    if (rawValue === undefined || extra !== undefined) continue;
    const [token, priority, extraPriority] = rawValue.split('!');
    const value = token.trim();
    const important = priority?.trim() === 'important';
    if (!value || extraPriority !== undefined || (priority !== undefined && !important)) continue;
    const property = rawProperty.trim();
    const reset = cssWideValues.has(value);
    if (property === 'all' && reset) {
      display = inlineWinner(display, { hidden: false, important });
      visibility = inlineWinner(visibility, { hidden: false, important });
    }
    if (property === 'display') {
      // A display value outside this small proof may make the iframe visible.
      display = inlineWinner(display, { hidden: value === 'none', important });
    }
    if (property === 'visibility' && (reset || ['hidden', 'collapse', 'visible'].includes(value))) {
      visibility = inlineWinner(visibility, { hidden: value === 'hidden' || value === 'collapse', important });
    }
  }
  // A descendant can override inherited visibility, but cannot undo an ancestor's display:none.
  const winners = target === 'descendants' ? [display] : [display, visibility];
  return winners.some((winner) => winner?.hidden && (!requiresPriority || winner.important));
}

function isPresentationalRole(element: MarkupElement): boolean {
  const role = attributeNamed(element, 'role');
  if (!role) return false;
  if (role.value.kind === 'dynamic') return true;
  return ['presentation', 'none'].includes(role.value.text.trim().toLowerCase());
}

function isFirstSummary(parent: MarkupElement | undefined, branch: MarkupElement | undefined): boolean {
  if (parent?.tagName !== 'details' || branch?.tagName !== 'summary') return false;
  // A component may render a summary before the first native summary in the source.
  return parent.children.find((child) => !child.isIntrinsic || child.tagName === 'summary') === branch;
}

function blocksFocusBranch(element: MarkupElement, branch?: MarkupElement): boolean {
  if (element.tagName === 'fieldset' && hasAttribute(element, 'disabled')) {
    return (
      branch?.tagName !== 'legend' ||
      element.children.find((child) => !child.isIntrinsic || child.tagName === 'legend') !== branch
    );
  }
  return (
    element.tagName === 'details' &&
    staticAttributeText(element, 'open') === undefined &&
    !isFirstSummary(element, branch)
  );
}

// A native control retains its implicit role when focusable, including with tabindex="-1".
function mayBePresentationalControl(element: MarkupElement, ancestors: readonly MarkupElement[]): boolean {
  if (!isPresentationalRole(element)) return false;
  return (
    attributeNamed(element, 'role')?.value.kind === 'dynamic' ||
    hasAttribute(element, 'disabled') ||
    hasAttribute(element, 'inert') ||
    ancestors.some(
      (ancestor, index) =>
        hasAttribute(ancestor, 'inert') || blocksFocusBranch(ancestor, ancestors[index + 1] ?? element),
    )
  );
}

function mayPreventTabFocus(element: MarkupElement, branch?: MarkupElement): boolean {
  return (
    !element.isIntrinsic ||
    element.hasSpreadAttributes ||
    hasAttribute(element, 'hidden') ||
    hasAttribute(element, 'inert') ||
    hasAttribute(element, 'style') ||
    hasAttribute(element, 'popover') ||
    hasAttribute(element, 'v-show') ||
    element.tagName === 'template' ||
    element.tagName === 'datalist' ||
    element.tagName === 'iframe' ||
    blocksFocusBranch(element, branch) ||
    (element.tagName === 'dialog' && staticAttributeText(element, 'open') === undefined)
  );
}

export {
  blocksFocusBranch,
  contentSettingAttributes,
  finding,
  hasAttribute,
  hasHiddenInlineStyle,
  isCertainlyHidden,
  isFirstSummary,
  isHiddenFromAssistiveTechnology,
  isPossiblyHidden,
  isPresentationalRole,
  isStaticValue,
  mayBePresentationalControl,
  mayPreventTabFocus,
  maySupplyName,
};
