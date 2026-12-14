import type { Finding } from '../shared/types.js';
import { attributeNamed, serverTemplateMarker, staticAttributeText, walkElements } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { blocksFocusBranch } from './rule-utilities.js';

const focusControls = new Set(['button', 'input', 'select', 'textarea']);
const unavailableContainers = new Set([
  'audio',
  'datalist',
  'iframe',
  'math',
  'noscript',
  'object',
  'svg',
  'template',
  'video',
]);
const visibilityAttributes = new Set(['hidden', 'inert', 'popover', 'style']);
const stylesheetToken = /(?:^|[\t\n\f\r ])stylesheet(?=$|[\t\n\f\r ])/i;

interface AutofocusScope {
  first?: MarkupElement;
  reported?: true;
}

function hasManagedVisibilityOrFocus(root: MarkupElement): boolean {
  for (const element of walkElements([root])) {
    if (element.tagName === 'script' || element.tagName === 'style') return true;
    if (element.attributes.some(({ name }) => name.startsWith('on'))) return true;
    if (element.tagName !== 'link') continue;
    const relation = staticAttributeText(element, 'rel');
    // Attribute values retain character references, which can encode a stylesheet token.
    if (relation && (relation.includes('&') || stylesheetToken.test(relation))) return true;
  }
  return false;
}

function isUnavailable(element: MarkupElement): boolean {
  const { tagName } = element;
  const ariaHidden = attributeNamed(element, 'aria-hidden')?.value;
  return (
    !element.isIntrinsic ||
    element.isConditional === true ||
    element.hasSpreadAttributes ||
    unavailableContainers.has(tagName) ||
    element.attributes.some(({ name }) => visibilityAttributes.has(name)) ||
    ariaHidden?.kind === 'dynamic' ||
    ariaHidden?.text.trim().toLowerCase() === 'true' ||
    (tagName === 'dialog' && staticAttributeText(element, 'open') === undefined)
  );
}

function isAutofocusControl(element: MarkupElement): boolean {
  if (
    !focusControls.has(element.tagName) ||
    staticAttributeText(element, 'autofocus') === undefined ||
    attributeNamed(element, 'disabled')
  )
    return false;
  if (element.tagName !== 'input') return true;
  const type = attributeNamed(element, 'type')?.value;
  if (!type) return true;
  // A character reference preserved by the tokenizer can change the browser's input type.
  return (
    type.kind === 'static' && !type.text.includes('&') && !['hidden', 'radio'].includes(type.text.trim().toLowerCase())
  );
}

function competingAutofocusFindings(document: MarkupDocument): Finding[] {
  if (!document.standaloneHtml || !/\bautofocus\b/i.test(document.text) || serverTemplateMarker.test(document.text))
    return [];
  const [root] = document.roots;
  if (document.roots.length !== 1 || root.tagName !== 'html' || isUnavailable(root)) return [];
  const body = root.children.find(({ tagName }) => tagName === 'body');
  if (!body || hasManagedVisibilityOrFocus(root)) return [];
  const findings: Finding[] = [];

  function visit(element: MarkupElement, inheritedScope: AutofocusScope): void {
    if (isUnavailable(element)) return;
    const scope: AutofocusScope = element.tagName === 'dialog' ? {} : inheritedScope;
    if (!scope.reported && isAutofocusControl(element)) {
      if (!scope.first) scope.first = element;
      else {
        const { line, column } = element;
        findings.push({
          file: document.file,
          line,
          column,
          ruleId: 'a11y-competing-autofocus',
          message:
            'More than one visible control requests autofocus in this scope. Choose which should receive focus first.',
          contextualReason: 'Verify the intended initial focus and whether the controls are available together.',
          related: [{ file: document.file, line: scope.first.line, column: scope.first.column }],
        });
        scope.reported = true;
      }
    }
    for (const child of element.children) {
      if (!blocksFocusBranch(element, child)) visit(child, scope);
    }
  }

  visit(body, {});
  return findings;
}

export { competingAutofocusFindings };
