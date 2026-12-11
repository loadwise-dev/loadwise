import { validRoleNames } from './aria-tables.js';
import { attributeNamed, staticAttributeText } from './markup.js';
import type { MarkupElement } from './markup.js';
import { finding, hasAttribute, isPossiblyHidden, isStaticValue } from './rule-utilities.js';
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
  if (checked && (role !== 'radio' || checked.kind === 'dynamic' || checked.text.trim())) return [];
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

export { placeholderLinkAction, roleMissingChecked };
