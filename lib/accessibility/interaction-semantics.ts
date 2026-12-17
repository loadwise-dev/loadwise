import { validRoleNames } from './aria-tables.js';
import { styleMayHide } from './document-reference-rules.js';
import { attributeNamed, keyboardHandlerNames, staticAttributeText } from './markup.js';
import type { MarkupElement } from './markup.js';
import { finding, hasAttribute, isFirstSummary, isPossiblyHidden, isStaticValue } from './rule-utilities.js';
import type { ElementRule } from './rules.js';

// Attributes that give the anchor a destination at runtime: Angular `routerLink`, UI-Router `uiSref`/`ui-sref`,
// ng-bootstrap `ngbNavLink`, a router `to`, or a download.
const linkDestinationDirectives: readonly string[] = [
  'download',
  'routerlink',
  'to',
  'uisref',
  'ui-sref',
  'ngbnavlink',
];
const noOpLinkDestination = /^javascript:\s*(?:void\s*\(\s*0\s*\)\s*)?;?$/i;

function inSvgScope(ancestors: readonly MarkupElement[], cache: WeakMap<MarkupElement, boolean>): boolean {
  let inSvg = false;
  let boundary = ancestors.length - 1;
  for (; boundary >= 0; boundary--) {
    const ancestor = ancestors[boundary];
    const known = cache.get(ancestor);
    if (known !== undefined) {
      inSvg = known;
      break;
    }
    // foreignObject returns to HTML. A nested SVG establishes a new SVG scope.
    const { tagName } = ancestor;
    if (tagName === 'svg' || tagName.toLowerCase() === 'foreignobject') {
      inSvg = tagName === 'svg';
      break;
    }
  }
  for (let index = Math.max(boundary, 0); index < ancestors.length; index++) cache.set(ancestors[index], inSvg);
  return inSvg;
}

function linkDestination(
  element: MarkupElement,
  ancestors: readonly MarkupElement[],
  svgLinkScopes: WeakMap<MarkupElement, boolean>,
) {
  const href = attributeNamed(element, 'href');
  if (href) return href.value;
  const xlink = attributeNamed(element, 'xlink:href') ?? attributeNamed(element, 'xlinkhref');
  if (!xlink) return;
  return inSvgScope(ancestors, svgLinkScopes) ? xlink.value : undefined;
}

function isHiddenLinkAncestor(element: MarkupElement, cache: WeakMap<MarkupElement, boolean>): boolean {
  const known = cache.get(element);
  if (known !== undefined) return known;
  const hidden = !element.isIntrinsic || ['iframe', 'template'].includes(element.tagName) || isPossiblyHidden(element);
  cache.set(element, hidden);
  return hidden;
}

const placeholderLinkAction: ElementRule = (
  element,
  { document, ancestors, includesOtherTemplates, hiddenLinkAncestors, svgLinkScopes },
) => {
  if (element.tagName !== 'a' || !element.isIntrinsic || element.hasSpreadAttributes || includesOtherTemplates)
    return [];
  const handler = attributeNamed(element, 'onclick');
  const click = handler?.nonActivating ? undefined : handler?.value;
  if (!click || (click.kind === 'static' && !click.text.trim())) return [];
  if (linkDestinationDirectives.some((name) => hasAttribute(element, name)) || isPossiblyHidden(element)) return [];
  if (ancestors.some((ancestor) => isHiddenLinkAncestor(ancestor, hiddenLinkAncestors))) return [];
  const destination = linkDestination(element, ancestors, svgLinkScopes);
  if (destination?.kind === 'dynamic') return [];
  const href = destination?.text.trim() ?? '';
  if (href && !noOpLinkDestination.test(href) && !(href === '#' && isStaticValue(element, 'role', 'button'))) return [];
  return [
    finding(
      document,
      element,
      'a11y-placeholder-link-action',
      'This anchor has a click handler but no usable destination. Use a native button for an action or give the link a real destination for navigation.',
    ),
  ];
};

function checkedStateMayBeHidden(element: MarkupElement): boolean {
  return isPossiblyHidden(element) || hasAttribute(element, 'inert');
}

const roleMissingChecked: ElementRule = (element, { document, ancestors }) => {
  if (!element.isIntrinsic || element.hasSpreadAttributes) return [];
  const role = staticAttributeText(element, 'role')
    ?.trim()
    .toLowerCase()
    .split(/\s+/)
    .find((token) => validRoleNames.has(token));
  if (role !== 'checkbox' && role !== 'switch' && role !== 'radio') return [];
  const checked = attributeNamed(element, 'aria-checked')?.value;
  if (checked && (checked.kind === 'dynamic' || checked.text.trim())) return [];
  if (checkedStateMayBeHidden(element) || ancestors.some(checkedStateMayBeHidden)) return [];
  const nativeType = role === 'radio' ? 'radio' : 'checkbox';
  const type = attributeNamed(element, 'type')?.value;
  if (element.tagName === 'input' && (type?.kind === 'dynamic' || isStaticValue(element, 'type', nativeType)))
    return [];
  return [
    finding(
      document,
      element,
      'a11y-aria-role-missing-checked',
      `The explicit ${role} role has no aria-checked state. Expose the control's actual checked state or use a native ${nativeType}.`,
    ),
  ];
};

// Elements with no built-in keyboard behaviour; a click handler on one needs a role and a key handler.
const nonInteractiveTags: ReadonlySet<string> = new Set([
  'div',
  'span',
  'p',
  'li',
  'ul',
  'ol',
  'section',
  'article',
  'header',
  'footer',
  'main',
  'nav',
  'aside',
  'td',
  'tr',
  'img',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
]);

function hasNonnegativeTabindex(text: string): boolean {
  return /^[\t\n\f\r ]*(?:\+?\d+|-0+)[\t\n\f\r ]*$/.test(text);
}

const tabbableControls = new Set(['button', 'select', 'textarea', 'input']);
const nonRenderedTags = new Set([
  'base',
  'head',
  'link',
  'meta',
  'noscript',
  'param',
  'script',
  'source',
  'style',
  'title',
  'track',
]);

function isEditingHost(element: MarkupElement, ancestors: readonly MarkupElement[]): boolean {
  const editable = staticAttributeText(element, 'contenteditable')?.toLowerCase();
  if (editable !== '' && editable !== 'true' && editable !== 'plaintext-only') return false;
  // Nested editable regions are not separate Tab stops unless they have a tabindex.
  const parent = ancestors.findLast((ancestor) => hasAttribute(ancestor, 'contenteditable'));
  return !parent || isStaticValue(parent, 'contenteditable', 'false');
}

function isKnownTabStop(element: MarkupElement, ancestors: readonly MarkupElement[] = []): boolean {
  const tabindex = attributeNamed(element, 'tabindex');
  if (tabindex && (tabindex.value.kind !== 'static' || !hasNonnegativeTabindex(tabindex.value.text))) return false;
  if (tabindex && !tabbableControls.has(element.tagName))
    return element.isIntrinsic && !nonRenderedTags.has(element.tagName);
  if (element.tagName === 'summary') return isFirstSummary(ancestors.at(-1), element);
  if (element.tagName === 'audio' || element.tagName === 'video')
    return staticAttributeText(element, 'controls') !== undefined;
  if (element.tagName === 'a' || element.tagName === 'area') return staticAttributeText(element, 'href') !== undefined;
  if (!tabbableControls.has(element.tagName)) return isEditingHost(element, ancestors);
  if (hasAttribute(element, 'disabled')) return false;
  if (element.tagName !== 'input') return true;
  const type = attributeNamed(element, 'type');
  return !type || (type.value.kind === 'static' && !['hidden', 'radio'].includes(type.value.text.trim().toLowerCase()));
}

function disabledByFieldset(ancestors: readonly MarkupElement[]): boolean {
  return ancestors.some((ancestor, index) => {
    if (ancestor.tagName !== 'fieldset' || !hasAttribute(ancestor, 'disabled')) return false;
    // Only descendants of the fieldset's first direct legend are exempt.
    const branch = ancestors[index + 1];
    return branch?.tagName !== 'legend' || ancestor.children.find((child) => child.tagName === 'legend') !== branch;
  });
}

function canDelegateActivation(child: MarkupElement | undefined, ancestors: readonly MarkupElement[]): boolean {
  if (
    !child ||
    isPossiblyHidden(child) ||
    styleMayHide(child) ||
    hasAttribute(child, 'inert') ||
    hasAttribute(child, 'disabled') ||
    (hasAttribute(child, 'aria-disabled') && !isStaticValue(child, 'aria-disabled', 'false')) ||
    disabledByFieldset(ancestors)
  )
    return false;
  const tabindex = attributeNamed(child, 'tabindex');
  return !tabindex || (tabindex.value.kind === 'static' && hasNonnegativeTabindex(tabindex.value.text));
}

// A Vue field wrapper can forward a click to its nested editor without taking an action of its own.
function delegatesFocus(element: MarkupElement, ancestors: readonly MarkupElement[]): boolean {
  const click = attributeNamed(element, 'onclick')?.value;
  if (click?.kind !== 'dynamic' || !click.focusTarget) return false;
  return element.children.some((child) => {
    const ref = staticAttributeText(child, 'ref');
    return (
      ref !== undefined &&
      ref.replaceAll(/-([a-z])/g, (_, letter: string) => letter.toUpperCase()) === click.focusTarget &&
      !child.hasSpreadAttributes &&
      !child.isConditional &&
      attributeNamed(child, 'value')?.twoWayBinding &&
      child.attributes.some(({ name }) => keyboardHandlerNames.has(name)) &&
      canDelegateActivation(child, ancestors)
    );
  });
}

// The wrapper's only text field, when the elements between them cannot hide it or take it out of the Tab order.
function nestedFocusTarget(wrapper: MarkupElement, ancestors: readonly MarkupElement[]): MarkupElement | undefined {
  const path: MarkupElement[] = [];
  const search = (element: MarkupElement): MarkupElement | undefined => {
    path.push(element);
    for (const child of element.children) {
      if (child.tagName === 'input' || child.tagName === 'textarea') return child;
      const found = search(child);
      if (found) return found;
    }
    path.pop();
  };
  const target = search(wrapper);
  if (
    !target ||
    target.isConditional ||
    path.slice(1).some((between) => between.hasSpreadAttributes || between.isConditional)
  )
    return;
  if (
    path
      .slice(1)
      .some((between) => isPossiblyHidden(between) || styleMayHide(between) || hasAttribute(between, 'inert'))
  )
    return;
  // The click value already depends on the flag that disables the field, so only the other blockers apply.
  const enabled = { ...target, attributes: target.attributes.filter(({ name }) => name !== 'disabled') };
  return canDelegateActivation(enabled, [...ancestors, ...path]) ? target : undefined;
}

const clickKeyLintRules =
  /click-events-have-key-events|interactive-supports-focus|no-static-element-interactions|no-noninteractive-element-interactions|useKeyWithClickEvents|noStaticElementInteractions|noNoninteractiveElementInteractions/;
const lintDirective =
  /^\s*(?:\/\/|\/\*+|<!--|\{\s*\/\*)\s*(?:(?:eslint|oxlint)-(disable-next-line|disable|enable)\b(.*)|biome-ignore\s+(.*))/;

// An eslint, oxlint or biome comment above the element that names one of the click-without-key rules: someone
// already weighed this exact pattern, but the source cannot show whether the keyboard path they relied on exists.
function suppressedByLintDirective(text: string, elementLine: number): boolean {
  if (!/(?:eslint|oxlint)-(?:disable|enable)|biome-ignore/.test(text)) return false;
  const lines = text.split(/\r?\n/);
  let rangeOpen = false;
  let nextLineSuppressed = false;
  for (const line of lines.slice(0, elementLine - 1)) {
    const directive = lintDirective.exec(line);
    if (!directive) {
      nextLineSuppressed = false;
      continue;
    }
    const [, kind, rules = '', biomeRules = ''] = directive;
    const names = kind ? rules : biomeRules;
    if (kind === 'enable')
      rangeOpen = rangeOpen && !(/^(?:\*\/|--!?>|\}|\s)*$/.test(names) || clickKeyLintRules.test(names));
    else if (!clickKeyLintRules.test(names)) continue;
    else if (kind === 'disable') rangeOpen = true;
    else nextLineSuppressed = true;
  }
  return rangeOpen || nextLineSuppressed;
}

function customButtonFindings(
  element: MarkupElement,
  document: Parameters<typeof finding>[0],
  ancestors: readonly MarkupElement[],
  hasKeyHandler: boolean,
): ReturnType<ElementRule> {
  if (!isStaticValue(element, 'role', 'button')) return [];
  if (ancestors.some((ancestor) => !ancestor.isIntrinsic || ancestor.hasSpreadAttributes)) return [];
  const focus = attributeNamed(element, 'tabindex');
  if (focus?.value.kind === 'dynamic' || hasAttribute(element, 'contenteditable')) return [];
  const hasTabStop = focus?.value.kind === 'static' && hasNonnegativeTabindex(focus.value.text);
  // A negative tabindex may be intentional for a roving focus pattern.
  if (!hasTabStop && focus?.value.kind === 'static' && /^-\d+$/.test(focus.value.text.trim())) return [];
  if (hasTabStop && hasKeyHandler) return [];
  const missing = [!hasTabStop && 'a Tab stop', !hasKeyHandler && 'a keyboard activation handler']
    .filter(Boolean)
    .join(' and ');
  return [
    finding(
      document,
      element,
      'a11y-clickable-non-interactive',
      `This custom button has a click handler, but its markup does not show ${missing}. Check for delegated handling. Prefer a native button, or support focus and activation with Enter and Space.`,
    ),
  ];
}

function delegatedActivationReview(
  element: MarkupElement,
  document: Parameters<typeof finding>[0],
  ancestors: readonly MarkupElement[],
): ReturnType<ElementRule> | undefined {
  const reviewFor = (message: string, contextualReason: string): ReturnType<ElementRule> => {
    const review = finding(document, element, 'a11y-clickable-non-interactive', message);
    review.contextualReason = contextualReason;
    return [review];
  };
  if (delegatesFocus(element, ancestors)) {
    return reviewFor(
      'Verify that the nested editor can receive keyboard focus without clicking the wrapper.',
      'The wrapper only calls focus on a matching editor ref with a keyboard handler.',
    );
  }
  if (element.focusRepeatsClick && nestedFocusTarget(element, ancestors)) {
    return reviewFor(
      'Verify that the nested text field receives keyboard focus and starts editing without clicking the wrapper.',
      'The wrapper and its only text field set the same state when clicked or focused.',
    );
  }
  if (canDelegateActivation(element.repeatedStateChild, ancestors)) {
    return reviewFor(
      'Verify that activating the child with a keyboard also clears the wrapper’s visual state.',
      'The wrapper and its only child both clear the same state used for styling.',
    );
  }
  return undefined;
}

const clickableNonInteractive: ElementRule = (element, { document, ancestors }) => {
  if (!element.isIntrinsic || !nonInteractiveTags.has(element.tagName) || element.hasSpreadAttributes) return [];
  if (!element.attributes.some(({ name, nonActivating }) => name === 'onclick' && !nonActivating)) return [];
  if (isPossiblyHidden(element) || ancestors.some(isPossiblyHidden)) return [];
  const hasKeyHandler = element.attributes.some(({ name }) => keyboardHandlerNames.has(name));
  if (attributeNamed(element, 'role')) return customButtonFindings(element, document, ancestors, hasKeyHandler);
  if (hasKeyHandler) return [];
  const review = delegatedActivationReview(element, document, ancestors);
  if (review) return review;
  const plain = finding(
    document,
    element,
    'a11y-clickable-non-interactive',
    `A click handler on <${element.tagName}> cannot be reached or activated with a keyboard or announced by a screen reader. Use a <button>, or add a role, tabIndex and a key handler.`,
  );
  const clicks = element.attributes.filter(({ name, nonActivating }) => name === 'onclick' && !nonActivating);
  if (clicks.every(({ capturePhase }) => capturePhase)) {
    plain.contextualReason =
      'The handler runs in the capture phase, which observes clicks on the descendants rather than activating the wrapper itself.';
  } else if (suppressedByLintDirective(document.text, element.line)) {
    plain.contextualReason =
      'A lint directive above this element disables the matching click-without-key rule; confirm the keyboard path it relies on.';
  }
  return [plain];
};

export { clickableNonInteractive, isKnownTabStop, placeholderLinkAction, roleMissingChecked, tabbableControls };
