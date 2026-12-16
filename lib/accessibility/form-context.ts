import { attributeNamed, staticAttributeText } from './markup.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';

export interface FormContext {
  formsById: ReadonlyMap<string, MarkupElement | undefined>;
  /** The enclosing elements, outermost first. */
  ancestors: readonly MarkupElement[];
  /** Static ids that a label's `for` points at. */
  labelledIds: ReadonlySet<string>;
  /** A label with a computed `for` may point at any control. */
  hasDynamicLabelFor: boolean;
  /** An opaque subtree may render a label with an out-of-line target. */
  hasOpaqueLabels: boolean;
}

function isLabelLike(element: MarkupElement): boolean {
  return element.tagName === 'label' || !element.isIntrinsic;
}

const thymeleafFragmentAttribute = /^(?:th:|data-th-)(?:insert|replace|include)$/;

// Labels of components count too: a `<Label htmlFor="x">` names the control with that id just as a `<label>` does.
function formAndLabelTargets(document: MarkupDocument) {
  const formsById = new Map<string, MarkupElement | undefined>();
  const labelledIds = new Set<string>();
  let hasDynamicLabelFor = false;
  let hasOpaqueLabels = false;
  const mayIncludeThymeleafFragments = document.standaloneHtml && /(?:th:|data-th-)/i.test(document.text);
  function visit(element: MarkupElement): void {
    if (element.tagName === 'template') return;
    hasOpaqueLabels ||= element.mayContainLabels === true;
    if (mayIncludeThymeleafFragments)
      hasOpaqueLabels ||= element.attributes.some(({ name }) => thymeleafFragmentAttribute.test(name));
    if (element.isIntrinsic && element.tagName === 'form') {
      const id = staticAttributeText(element, 'id');
      if (id) formsById.set(id, formsById.has(id) ? undefined : element);
    }
    const target = isLabelLike(element) ? attributeNamed(element, 'for') : undefined;
    if (target?.value.kind === 'static') labelledIds.add(target.value.text);
    else if (target) hasDynamicLabelFor = true;
    for (const child of element.children) visit(child);
  }
  for (const root of document.roots) visit(root);
  return { labelledIds, hasDynamicLabelFor, hasOpaqueLabels, formsById };
}

function labelMayTargetId(
  id: MarkupAttribute,
  { labelledIds, hasDynamicLabelFor, hasOpaqueLabels }: FormContext,
): boolean {
  return hasDynamicLabelFor || hasOpaqueLabels || id.value.kind === 'dynamic' || labelledIds.has(id.value.text);
}

function formMayDisableAutocomplete(element: MarkupElement, { ancestors, formsById }: FormContext): boolean {
  const form = attributeNamed(element, 'form');
  if (form?.value.kind === 'dynamic') return true;
  // A present, empty reference has no form owner, even inside a form.
  if (form?.value.text === '') return false;
  const owner = form
    ? formsById.get(form.value.text)
    : ancestors.findLast((ancestor) => ancestor.isIntrinsic && ancestor.tagName === 'form');
  if (!owner) return !!form;
  const policy = attributeNamed(owner, 'autocomplete');
  return (
    owner.hasSpreadAttributes || policy?.value.kind === 'dynamic' || policy?.value.text.trim().toLowerCase() === 'off'
  );
}

// In a message editor, the participant address may belong to someone other than the visitor.
function isMessageAddress(element: MarkupElement): boolean {
  if (staticAttributeText(element, 'type')?.toLowerCase() !== 'email') return false;
  const value = attributeNamed(element, 'value')?.value;
  if (value?.kind !== 'dynamic' || !value.valueField) return false;
  const placeholder = staticAttributeText(element, 'placeholder')?.trim() ?? '';
  if (/^(?:(?:global|default)?to|recipient)(?:email)?$/i.test(value.valueField))
    return /(?:^recipient@)|\bSMTP_TO\b/i.test(placeholder);
  return (
    /^(?:(?:global|default)?from|sender)(?:email)?$/i.test(value.valueField) &&
    /(?:^sender@)|\bSMTP_FROM\b/i.test(placeholder)
  );
}

function isHiddenFilePicker(element: MarkupElement, document: MarkupDocument): boolean {
  const display = document.scopedDisplay;
  if (
    !display ||
    element.tagName !== 'input' ||
    staticAttributeText(element, 'type')?.toLowerCase() !== 'file' ||
    !staticAttributeText(element, 'ref') ||
    attributeNamed(element, 'style') ||
    element.attributes.filter(({ name }) => name === 'class').length !== 1
  )
    return false;
  const classes = (staticAttributeText(element, 'class') ?? '').split(/[ \t\n\f\r]+/);
  return classes.some((name) => display.hidden.has(name)) && !classes.some((name) => display.overrides.has(name));
}

export { formAndLabelTargets, formMayDisableAutocomplete, labelMayTargetId, isMessageAddress, isHiddenFilePicker };
