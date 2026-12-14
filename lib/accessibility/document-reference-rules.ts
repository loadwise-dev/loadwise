import type { Finding } from '../shared/types.js';
import { attributeNamed, walkElements } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { finding, hasAttribute, isPossiblyHidden, isStaticValue, maySupplyName } from './rule-utilities.js';

type DocumentIds = ReadonlyMap<string, readonly MarkupElement[]>;
const maxTargetsPerId = 2;

interface DocumentReferenceContext {
  document: MarkupDocument;
  ancestors: readonly MarkupElement[];
  documentIds?: DocumentIds;
  svgVisibility: WeakMap<MarkupElement, SvgVisibility>;
}

interface SvgVisibility {
  mayHide: boolean;
  hiddenByPresentation: boolean;
}

function isUncertainMarkup(element: MarkupElement): boolean {
  return (
    !element.isIntrinsic ||
    element.hasSpreadAttributes ||
    element.isConditional === true ||
    element.tagName === 'template'
  );
}

// The tokenizer keeps attribute source text, including numeric and named HTML references.
const possibleCharacterReference = /&(?:#(?:x[\da-f]|\d)|[a-z])/i;
const inlineDisplayNone = /(?:^|;)\s*display\s*:\s*none\s*(?:!\s*important\s*)?(?:;|$)/i;
const inlineVisibility = /(?:^|;)\s*visibility\s*:([^;]+)/gi;
const visibleValue = /^\s*visible\s*(?:!\s*important\s*)?$/i;
// ARIA 1.3 adds `image` as a synonym of `img`, so either names an SVG that must have an accessible name.
const imageRoles = ['img', 'image'];

function styleMayHide(element: MarkupElement): boolean {
  const style = attributeNamed(element, 'style')?.value;
  if (!style || style.kind === 'dynamic') return style?.kind === 'dynamic';
  const text = style.text;
  // Comments can separate CSS tokens. Defer styles whose visibility needs a CSS parser.
  if (text.includes('/*') || inlineDisplayNone.test(text)) return true;
  for (const [, value] of text.matchAll(inlineVisibility)) {
    if (value?.trim() && !visibleValue.test(value)) return true;
  }
  return false;
}

function elementVisibility(element: MarkupElement, cache: WeakMap<MarkupElement, SvgVisibility>): SvgVisibility {
  const known = cache.get(element);
  if (known) return known;
  const visibility = {
    mayHide: isUncertainMarkup(element) || isPossiblyHidden(element) || styleMayHide(element),
    hiddenByPresentation:
      isStaticValue(element, 'display', 'none') ||
      isStaticValue(element, 'visibility', 'hidden') ||
      isStaticValue(element, 'visibility', 'collapse'),
  };
  cache.set(element, visibility);
  return visibility;
}

function svgAncestorMayHide(
  ancestors: readonly MarkupElement[],
  cache: WeakMap<MarkupElement, SvgVisibility>,
  mayHide: (element: MarkupElement) => boolean = (element) => elementVisibility(element, cache).mayHide,
): boolean {
  let inSvg = false;
  for (const ancestor of ancestors) {
    const visibility = elementVisibility(ancestor, cache);
    if (mayHide(ancestor)) return true;
    inSvg ||= ancestor.tagName === 'svg';
    if (inSvg && visibility.hiddenByPresentation) return true;
    // The presentation attribute has no effect on HTML descendants of foreignObject.
    if (ancestor.tagName === 'foreignobject') inSvg = false;
  }
  return false;
}

function svgImageMissingName(
  element: MarkupElement,
  { document, ancestors, documentIds, svgVisibility }: DocumentReferenceContext,
): Finding[] {
  if (
    element.tagName !== 'svg' ||
    isUncertainMarkup(element) ||
    !imageRoles.some((role) => isStaticValue(element, 'role', role))
  )
    return [];
  const visibility = elementVisibility(element, svgVisibility);
  if (visibility.mayHide || visibility.hiddenByPresentation || svgAncestorMayHide(ancestors, svgVisibility)) return [];
  // A title attribute is a name source for an SVG image in axe-core and in browsers that read it as a tooltip.
  if (maySupplyName(element, 'aria-label') || maySupplyName(element, 'title')) return [];
  if (hasAttribute(element, 'v-html') || attributeNamed(element, 'dangerouslysetinnerhtml')?.value.kind === 'dynamic')
    return [];
  if (
    labelledByMaySupplyName(element, documentIds) ||
    element.children.some(
      (child) => child.tagName === 'title' && (child.staticText === undefined || !!child.staticText.trim()),
    )
  )
    return [];
  return [
    finding(
      document,
      element,
      'a11y-svg-image-missing-name',
      'This SVG is exposed as an image but has no accessible name. Add a meaningful title or ARIA label.',
    ),
  ];
}

function idRefTokens(value: string): string[] {
  // HTML space-separated tokens recognize only ASCII whitespace.
  return [...new Set(value.split(/[\t\n\f\r ]+/).filter(Boolean))];
}

// A blank aria-labelledby names nothing, and neither does one whose IDs a complete document proves absent; elsewhere the
// target may be rendered by another file.
function labelledByMaySupplyName(element: MarkupElement, documentIds: DocumentIds | undefined): boolean {
  const reference = attributeNamed(element, 'aria-labelledby');
  if (!reference) return false;
  if (reference.value.kind === 'dynamic') return true;
  return idRefTokens(reference.value.text).some(
    (token) => !documentIds || possibleCharacterReference.test(token) || documentIds.has(token),
  );
}

function invalidIdReference(element: MarkupElement, { document, documentIds }: DocumentReferenceContext): Finding[] {
  if (!documentIds) return [];
  const names =
    element.tagName === 'label'
      ? ['for', 'aria-labelledby', 'aria-describedby']
      : ['aria-labelledby', 'aria-describedby'];
  return names.flatMap((name) => {
    const attribute = attributeNamed(element, name);
    if (attribute?.value.kind !== 'static' || possibleCharacterReference.test(attribute.value.text)) return [];
    const tokens = name === 'for' ? [attribute.value.text].filter(Boolean) : idRefTokens(attribute.value.text);
    return tokens.flatMap((token) => {
      const targets = documentIds.get(token) ?? [];
      if (targets.length === 1 || (name === 'for' && targets.length === 0)) return [];
      const description = targets.length ? 'matches multiple IDs' : 'has no matching ID';
      return [
        {
          ...finding(
            document,
            attribute,
            'a11y-invalid-id-reference',
            `${name} refers to "${token}", which ${description} in this document.`,
          ),
          ...(targets.length > 0 && {
            related: targets.map(({ line, column }) => ({ file: document.file, line, column })),
          }),
        },
      ];
    });
  });
}

function indexCompleteDocumentIds(document: MarkupDocument, includesOtherTemplates: boolean): DocumentIds | undefined {
  const [html] = document.roots;
  if (
    includesOtherTemplates ||
    document.roots.length !== 1 ||
    html.tagName !== 'html' ||
    !html.children.some((child) => child.tagName === 'body')
  )
    return;
  const ids = new Map<string, MarkupElement[]>();
  for (const element of walkElements(document.roots)) {
    const attribute = attributeNamed(element, 'id');
    if (isUncertainMarkup(element) || element.tagName === 'script' || attribute?.value.kind === 'dynamic') return;
    const id = attribute?.value.text;
    if (!id) continue;
    if (possibleCharacterReference.test(id)) return;
    const targets = ids.get(id);
    // Two targets prove ambiguity, and bound the evidence attached to every reference.
    if (!targets) ids.set(id, [element]);
    else if (targets.length < maxTargetsPerId) targets.push(element);
  }
  return ids;
}

export {
  elementVisibility,
  indexCompleteDocumentIds,
  invalidIdReference,
  labelledByMaySupplyName,
  styleMayHide,
  svgAncestorMayHide,
  svgImageMissingName,
};
export type { DocumentReferenceContext };
