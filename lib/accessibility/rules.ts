// The accessibility rules over the shared element model; see markup.ts. Every rule favours silence: a spread, a dynamic
// value or a component may supply what the source does not show.
import path from 'node:path';
import { testPathKind, workspaceScopedPath } from '../shared/analysis/execution-context.js';
import type { Finding } from '../shared/types.js';
import { closestAttributeName, suggestedRoleName, validAttributeNames, validRoleNames } from './aria-tables.js';
import { documentLanguageReason, inlineScriptSetsDocumentLanguage } from './document-language.js';
import { wellFormedLanguageTag } from './language-tags.js';
import { jinjaHtmlFile } from './jinja-template.js';
import { attributeNamed, isOpaqueWrapper, serverTemplateMarker, staticAttributeText } from './markup.js';
import { skippedHeadingFindings } from './heading-order.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';

import {
  formAndLabelTargets,
  formMayDisableAutocomplete,
  labelMayTargetId,
  isMessageAddress,
  isHiddenFilePicker,
} from './form-context.js';
import type { FormContext } from './form-context.js';
import { buttonMissingName, nestedInteractive } from './native-interactive.js';
import {
  hasDocumentStylesheet,
  hasInlineEventHandlers,
  hasPageScriptingOrStyles,
  mediaAutoplay,
  videoCaptionsReview,
} from './media-rules.js';
import {
  clickableNonInteractive,
  isKnownTabStop,
  placeholderLinkAction,
  roleMissingChecked,
  tabbableControls,
} from './interaction-semantics.js';
import {
  indexCompleteDocumentIds,
  invalidIdReference,
  labelledByMaySupplyName,
  svgAncestorMayHide,
  svgImageMissingName,
} from './document-reference-rules.js';
import type { DocumentReferenceContext } from './document-reference-rules.js';
import { dataTableMissingHeaders } from './table-headers.js';
import {
  contentSettingAttributes,
  finding,
  hasAttribute,
  hasHiddenInlineStyle,
  isHiddenFromAssistiveTechnology,
  isPossiblyHidden,
  isPresentationalRole,
  isStaticValue,
  mayBePresentationalControl,
  mayPreventTabFocus,
  maySupplyName,
} from './rule-utilities.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';

interface RuleContext extends FormContext, DocumentReferenceContext {
  /** A server template can pull its labels from an include, a parent layout or a partial the file does not show. */
  includesOtherTemplates: boolean;
  isJinja: boolean;
  staticMediaDocument: boolean;
  mediaDocumentIds: DocumentReferenceContext['documentIds'];
  isStaticHtml: boolean;
  /** A `<style>` element or stylesheet link in the document can override an inline declaration with `!important`. */
  hasStylesheet: boolean;
  hiddenLinkAncestors: WeakMap<MarkupElement, boolean>;
  svgLinkScopes: WeakMap<MarkupElement, boolean>;
}

type ElementRule = (element: MarkupElement, context: RuleContext) => Finding[];

const unlabelledInputTypes: ReadonlySet<string> = new Set(['hidden', 'submit', 'button', 'reset', 'image']);
const labelledControlTags: ReadonlySet<string> = new Set(['input', 'select', 'textarea']);
const minimumZoomLimit = 2;
const plainHtmlFile = /\.html?$/i;
// "Learn more" and "more info" usually end a sentence whose words give the link its context, so they stay unreported.
const genericLinkTexts: ReadonlySet<string> = new Set([
  'click here',
  'click',
  'tap here',
  'here',
  'read more',
  'more',
  'link',
  'this link',
]);
// Common personal-data field names, normalized by isPersonalDataName.
const personalDataNames: ReadonlySet<string> = new Set([
  'email',
  'emailaddress',
  'phone',
  'phonenumber',
  'tel',
  'telephone',
  'givenname',
  'familyname',
  'firstname',
  'lastname',
  'streetaddress',
  'addressline1',
  'addressline2',
  'postalcode',
  'zip',
  'zipcode',
]);
const creditCardName = /^cc-/;
const personalDataInputTypes: ReadonlySet<string> = new Set(['email', 'tel']);
const textLikeInputTypes: ReadonlySet<string> = new Set(['', 'text', 'email', 'tel']);
// JSX `onChange`, Vue `@input`, Svelte `on:input` and Angular `(change)` all normalize to these names.
const valueChangeHandlers = ['onchange', 'oninput'];
// A link needs a destination to be a link; an `<a id>` or `<a name>` is an anchor target, not something users browse.
const linkDestinationAttributes: readonly string[] = ['href', 'routerlink', 'to'];
// Text after the last word that does not change what the link says: "Read more?" and "click here!" are generic too.
const linkTextTrailingPunctuation = /[\s.,;:!?>→»…-]/;
const htmlScript = /<script(?=[\s/>])/i;

function hasStaticAriaHidden(element: MarkupElement): boolean {
  return isStaticValue(element, 'aria-hidden', 'true');
}

function ariaHiddenFocus(element: MarkupElement, { document, ancestors }: RuleContext): Finding[] {
  if (!isKnownTabStop(element, ancestors) || mayPreventTabFocus(element)) return [];
  if (!hasStaticAriaHidden(element) && !ancestors.some(hasStaticAriaHidden)) return [];
  if (ancestors.some((ancestor, index) => mayPreventTabFocus(ancestor, ancestors[index + 1] ?? element))) return [];
  return [
    finding(
      document,
      element,
      'a11y-aria-hidden-focus',
      'Keyboard users can tab to this control while aria-hidden removes it from the accessibility tree. Keep an interactive control exposed, or make hidden content inert.',
    ),
  ];
}

// An element's own `hidden`, or its own or an ancestor's inline display:none, takes it out of the accessibility tree in
// every dialect. Only a stylesheet in the same document can override them: any rule beats `hidden`, and only an
// `!important` one beats an inline declaration.
function isHiddenByOwnMarkup(element: MarkupElement, { ancestors, hasStylesheet }: RuleContext): boolean {
  return (
    (!hasStylesheet && isVisuallyHiddenInStaticHtml(element)) ||
    hasHiddenInlineStyle(element, hasStylesheet) ||
    ancestors.some((ancestor) => hasHiddenInlineStyle(ancestor, hasStylesheet, 'descendants'))
  );
}

function isImageWithoutAlt(element: MarkupElement): boolean {
  if (element.tagName === 'input' && isStaticValue(element, 'type', 'image')) {
    const alt = attributeNamed(element, 'alt');
    return !alt || (alt.value.kind === 'static' && !alt.value.text.trim());
  }
  const isLinkedArea = element.tagName === 'area' && hasAttribute(element, 'href');
  return (element.tagName === 'img' || isLinkedArea) && !hasAttribute(element, 'alt');
}

function hiddenControl(element: MarkupElement, context: RuleContext): boolean {
  const hidden = attributeNamed(element, 'hidden');
  return !!hidden && (!context.hasStylesheet || hidden.value.kind === 'dynamic');
}

function hiddenImageAncestor(element: MarkupElement, context: RuleContext): boolean {
  const { ancestors, hasStylesheet } = context;
  // A linked area or focusable image can still receive keyboard focus under aria-hidden.
  const isImageInput = element.tagName === 'input';
  const skipAriaHidden = isImageInput || !isKnownTabStop(element, ancestors);
  return ancestors.some((ancestor) => {
    if (hasAttribute(ancestor, 'v-show') || (skipAriaHidden && isHiddenFromAssistiveTechnology(ancestor))) return true;
    if (isImageInput) return hiddenControl(ancestor, context);
    return (
      attributeNamed(ancestor, 'hidden')?.value.kind === 'dynamic' ||
      (!hasStylesheet && isVisuallyHiddenInStaticHtml(ancestor))
    );
  });
}

const imgMissingAlt: ElementRule = (element, context) => {
  const { document, ancestors, mediaDocumentIds } = context;
  if (!element.isIntrinsic || element.hasSpreadAttributes || !isImageWithoutAlt(element)) return [];
  if (isHiddenFromAssistiveTechnology(element) || isHiddenByOwnMarkup(element, context)) return [];
  if (maySupplyName(element, 'aria-label') || labelledByMaySupplyName(element, mediaDocumentIds)) return [];
  if (element.tagName === 'img' && maySupplyName(element, 'title')) return [];
  if (hiddenImageAncestor(element, context)) return [];
  if (element.tagName === 'input') {
    if (hiddenControl(element, context)) return [];
    const id = attributeNamed(element, 'id');
    if (
      maySupplyName(element, 'title') ||
      ancestors.some((ancestor) => !ancestor.isIntrinsic || ancestor.tagName === 'label') ||
      (id && labelMayTargetId(id, context))
    )
      return [];
    return [
      finding(
        document,
        element,
        'a11y-img-missing-alt',
        '<input type="image"> has no action name. Add alt text that describes what submitting the button does, such as alt="Search".',
      ),
    ];
  }
  if (isPresentationalRole(element) && !isKnownTabStop(element, ancestors)) return [];
  const message =
    element.tagName === 'area'
      ? 'This image-map link has no alternative text. Add alt text that describes its destination.'
      : '<img> has no alt attribute, so screen readers announce its file name or nothing. Add alt text that says what it shows, or alt="" when it is purely decorative.';
  return [finding(document, element, 'a11y-img-missing-alt', message)];
};

// Only a button with its own click handler that the source shows inside a form (or tied to one by its form attribute)
// is reported: outside a form the default submit type does nothing, and a typeless button without a handler is usually
// the form's submit button on purpose. A handler that always cancels the default action keeps the form from submitting.
const buttonMissingType: ElementRule = (element, { document, ancestors }) => {
  if (element.tagName !== 'button' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  const click = attributeNamed(element, 'onclick');
  if (hasAttribute(element, 'type') || !click || click.preventsDefault) return [];
  // A computed `disabled` may be false, so only a written one means the button cannot be clicked.
  if (staticAttributeText(element, 'disabled') !== undefined) return [];
  const form = ancestors.find((ancestor) => ancestor.tagName === 'form');
  if (!form && !hasAttribute(element, 'form')) return [];
  const result = finding(
    document,
    element,
    'a11y-button-missing-type',
    'This <button> has a click handler but no type, so a click also submits its form. Add type="button" when the handler is all it should do, or type="submit" when it should submit.',
  );
  if (
    form &&
    hasAttribute(form, 'formgroup') &&
    !hasAttribute(form, 'action') &&
    !hasAttribute(element, 'form') &&
    !hasAttribute(element, 'formaction') &&
    !hasAttribute(form, 'onsubmit') &&
    !hasAttribute(form, 'onngsubmit') &&
    /^submit[-_]?(?:button|btn)$/i.test(staticAttributeText(element, 'id') ?? '')
  ) {
    result.contextualReason = 'The button ID suggests it is intended to submit this form. Confirm the default action.';
  }
  return [result];
};

function invalidAttributeFinding(document: MarkupDocument, attribute: MarkupAttribute): Finding {
  const suggestion = closestAttributeName(attribute.name);
  const hint = suggestion ? ` Did you mean "${suggestion}"?` : '';
  return finding(
    document,
    attribute,
    'a11y-invalid-aria',
    `"${attribute.name}" is not a WAI-ARIA attribute, so assistive technology ignores it.${hint}`,
  );
}

function invalidRoleFinding(document: MarkupDocument, attribute: MarkupAttribute, role: string): Finding {
  const suggestion = suggestedRoleName(role.toLowerCase());
  const hint = suggestion ? ` Did you mean "${suggestion}"?` : '';
  return finding(
    document,
    attribute,
    'a11y-invalid-aria',
    `"${role}" is not a WAI-ARIA role, so assistive technology ignores it.${hint}`,
  );
}

// A role attribute is a fallback list, so it only fails when no token in it is a real role.
function invalidRoleToken(attribute: MarkupAttribute): string | undefined {
  if (attribute.value.kind !== 'static') return;
  const tokens = attribute.value.text.split(/\s+/).filter(Boolean);
  if (tokens.some((token) => validRoleNames.has(token.toLowerCase()))) return;
  return tokens[0];
}

const invalidAria: ElementRule = (element, { document }) => {
  if (!element.isIntrinsic) return [];
  const findings: Finding[] = [];
  for (const attribute of element.attributes) {
    if (attribute.name.startsWith('aria-') && !validAttributeNames.has(attribute.name)) {
      findings.push(invalidAttributeFinding(document, attribute));
    }
    if (attribute.name !== 'role') continue;
    const invalidRole = invalidRoleToken(attribute);
    if (invalidRole !== undefined) findings.push(invalidRoleFinding(document, attribute, invalidRole));
  }
  return findings;
};

function needsFormLabel(element: MarkupElement): boolean {
  if (!element.isIntrinsic || !labelledControlTags.has(element.tagName)) return false;
  if (element.tagName !== 'input') return true;
  const type = attributeNamed(element, 'type');
  if (!type) return true;
  // A computed type could be hidden or a button, so it stays unreported.
  return type.value.kind === 'static' && !unlabelledInputTypes.has(type.value.text.trim().toLowerCase());
}

function hasLabelFromContext(element: MarkupElement, context: RuleContext): boolean {
  const { ancestors, labelledIds } = context;
  // A control in a `<slot>`'s fallback content is labelled by whichever parent fills or wraps the slot.
  if (
    ancestors.some(
      (ancestor) => isOpaqueWrapper(ancestor) || ancestor.tagName === 'label' || ancestor.tagName === 'slot',
    )
  )
    return true;
  const id = attributeNamed(element, 'id');
  if (!id) return false;
  // A fragment may receive a label from its parent. A complete static page can rule that out for an exposed control.
  if (
    labelledIds.size === 0 &&
    (!context.documentIds ||
      !context.staticMediaDocument ||
      mayPreventTabFocus(element) ||
      svgAncestorMayHide(ancestors, context.svgVisibility, mayPreventTabFocus))
  )
    return true;
  return labelMayTargetId(id, context);
}

const missingFormLabel: ElementRule = (element, context) => {
  if (!needsFormLabel(element) || element.hasSpreadAttributes) return [];
  // A control the user and assistive technology never reach needs no label: a honeypot, a file input behind a button.
  if (
    hiddenControl(element, context) ||
    isHiddenFromAssistiveTechnology(element) ||
    mayBePresentationalControl(element, context.ancestors) ||
    isHiddenByOwnMarkup(element, context)
  )
    return [];
  // An aria-hidden ancestor alone does not take an otherwise tabbable control out of keyboard navigation.
  if (context.staticMediaDocument) {
    const hidesControl = isKnownTabStop(element) ? isVisuallyHiddenInStaticHtml : isHiddenInStaticHtml;
    if (context.ancestors.some(hidesControl)) return [];
  }
  if (context.includesOtherTemplates) return [];
  // A blank aria-label or title, or an aria-labelledby that names nothing, leaves the control unlabelled.
  if (
    ['aria-label', 'title'].some((name) => maySupplyName(element, name)) ||
    labelledByMaySupplyName(element, context.documentIds)
  )
    return [];
  if (hasLabelFromContext(element, context)) return [];
  // Browsers expose a placeholder as the name, so the problem is that the hint vanishes, not that nothing is announced.
  const problem = maySupplyName(element, 'placeholder')
    ? 'relies on its placeholder as its only label, which disappears while typing and is not a reliable name'
    : 'has no label, so screen readers announce it without saying what to enter';
  const result = finding(
    context.document,
    element,
    'a11y-missing-form-label',
    `<${element.tagName}> ${problem}. Wrap it in a <label>, point a <label for> at its id, or add aria-label.`,
  );
  if (isHiddenFilePicker(element, context.document))
    result.contextualReason =
      'Scoped CSS hides this file input. Check that its visible trigger has an accessible name.';
  return [result];
};

function markHtmlFixture(document: MarkupDocument, result: Finding): void {
  if (!plainHtmlFile.test(document.file)) return;
  const scopedPath = path.isAbsolute(document.file)
    ? workspaceScopedPath(document.file)
    : normalizeSlashes(document.file);
  const kind = testPathKind(scopedPath);
  if (kind === 'fixture' || kind === 'test-directory')
    result.contextualReason = 'HTML fixture for tests; verify whether this document is served to users.';
}

const htmlMissingLang: ElementRule = (element, { document }) => {
  if (element.tagName !== 'html' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (staticAttributeText(element, 'lang')?.trim() === '' || !hasAttribute(element, 'lang')) {
    const result = finding(
      document,
      element,
      'a11y-html-missing-lang',
      'The <html> element has no lang, so screen readers guess the language and may read the page with the wrong pronunciation. Add lang with the page language, such as lang="en".',
    );
    markHtmlFixture(document, result);
    if (!result.contextualReason && inlineScriptSetsDocumentLanguage(document))
      result.contextualReason = documentLanguageReason;
    return [result];
  }
  return [];
};

// Build-time placeholders (`%lang%`, `%VITE_APP_LANG%`, `__LANG__`, `$LANG`) and template expressions (`${locale}`,
// `[[lang]]`, `#{lang}`) are replaced before the browser reads the page. These characters are not typos of a language
// tag, so a value holding one is left alone; `en_US` or `en us` is still reported.
const languagePlaceholder = /[%${}[\]<>#@.]|^__/;

const htmlInvalidLang: ElementRule = (element, { document }) => {
  if (element.tagName !== 'html' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (element.attributes.some(({ name, value }) => name === 'lang' && value.kind === 'dynamic')) return [];
  const lang = staticAttributeText(element, 'lang');
  // The markup reader may leave character references encoded.
  if (!lang?.trim() || lang.includes('&') || languagePlaceholder.test(lang) || wellFormedLanguageTag(lang)) return [];
  return [
    finding(
      document,
      element,
      'a11y-html-invalid-lang',
      'The <html> lang value is not a well-formed BCP 47 language tag. Set it to the actual page language, such as en-US.',
    ),
  ];
};

function isHiddenInStaticHtml(element: MarkupElement): boolean {
  return hasStaticAriaHidden(element) || isVisuallyHiddenInStaticHtml(element);
}

function styleMayOverrideHidden(element: MarkupElement): boolean {
  if (!hasAttribute(element, 'style')) return false;
  const style = staticAttributeText(element, 'style');
  return style === undefined || /[&\\]|\/\*|(?:^|;)\s*(?:display|all)\s*:/i.test(style);
}

function isVisuallyHiddenInStaticHtml(element: MarkupElement): boolean {
  const hidden = staticAttributeText(element, 'hidden');
  // Hidden Until Found can be revealed without script. An entity in the raw attribute can encode that keyword.
  return (
    hidden !== undefined &&
    !hidden.includes('&') &&
    hidden.trim().toLowerCase() !== 'until-found' &&
    !styleMayOverrideHidden(element)
  );
}

const iframeMissingTitle: ElementRule = (element, context) => {
  const { document, ancestors, documentIds, mediaDocumentIds, staticMediaDocument } = context;
  if (element.tagName !== 'iframe' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  // A stylesheet's !important rules can override normal inline declarations, except in hidden <noscript> trackers.
  const hiddenInNoscript =
    ancestors.some((ancestor) => ancestor.tagName === 'noscript') && hasHiddenInlineStyle(element, false);
  if (
    maySupplyName(element, 'title') ||
    maySupplyName(element, 'aria-label') ||
    labelledByMaySupplyName(element, mediaDocumentIds) ||
    isHiddenFromAssistiveTechnology(element) ||
    (staticMediaDocument && documentIds && (isHiddenInStaticHtml(element) || ancestors.some(isHiddenInStaticHtml))) ||
    isHiddenByOwnMarkup(element, context) ||
    hiddenInNoscript
  ) {
    return [];
  }
  return [
    finding(
      document,
      element,
      'a11y-iframe-missing-title',
      'This <iframe> has no title, so screen readers cannot tell users what it contains. Add a title that describes the embedded content.',
    ),
  ];
};

const positiveTabindex: ElementRule = (element, { document }) => {
  const tabindex = attributeNamed(element, 'tabindex');
  if (!element.isIntrinsic || tabindex?.value.kind !== 'static') return [];
  const text = tabindex.value.text.trim();
  if (!/^\+?\d+$/.test(text) || Number.parseInt(text, 10) <= 0) return [];
  return [
    finding(
      document,
      tabindex,
      'a11y-positive-tabindex',
      `tabindex="${text}" moves this element ahead of the natural keyboard order, so Tab jumps around the page. Use tabIndex 0 or -1 and order the elements in the markup instead.`,
    ),
  ];
};

function viewportDirectives(content: string): Map<string, string> {
  const directives = new Map<string, string>();
  for (const part of content.split(/[,;]/)) {
    const [key, ...rest] = part.split('=');
    if (rest.length) directives.set(key.trim().toLowerCase(), rest.join('=').trim().toLowerCase());
  }
  return directives;
}

function zoomRestriction(directives: ReadonlyMap<string, string>): string | undefined {
  const userScalable = directives.get('user-scalable');
  if (userScalable === 'no' || userScalable === '0' || userScalable === 'false') return `user-scalable=${userScalable}`;
  const maximumScaleText = directives.get('maximum-scale');
  const maximumScale = maximumScaleText === undefined ? Number.NaN : Number.parseFloat(maximumScaleText);
  if (maximumScale < minimumZoomLimit) return `maximum-scale=${maximumScaleText}`;
  return undefined;
}

const viewportZoomDisabled: ElementRule = (element, { document }) => {
  if (element.tagName !== 'meta' || !element.isIntrinsic || !isStaticValue(element, 'name', 'viewport')) return [];
  const content = staticAttributeText(element, 'content');
  const restriction = content === undefined ? undefined : zoomRestriction(viewportDirectives(content));
  if (!restriction) return [];
  return [
    finding(
      document,
      element,
      'a11y-viewport-zoom-disabled',
      `The viewport meta tag sets ${restriction}, which can limit pinch zoom in the document where it is rendered. Remove it, or allow a maximum-scale of at least 2.`,
    ),
  ];
};

function normalizedLinkText(text: string): string {
  const normalized = text.replaceAll(/\s+/g, ' ').trim().toLowerCase();
  let end = normalized.length;
  while (end && linkTextTrailingPunctuation.test(normalized[end - 1])) end--;
  return normalized.slice(0, end);
}

const linkTextNotDescriptive: ElementRule = (element, { document, ancestors, documentIds }) => {
  if (element.tagName !== 'a' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (
    element.staticText === undefined ||
    maySupplyName(element, 'aria-label') ||
    labelledByMaySupplyName(element, documentIds)
  )
    return [];
  if (contentSettingAttributes.some((name) => hasAttribute(element, name))) return [];
  if (!linkDestinationAttributes.some((name) => hasAttribute(element, name))) return [];
  if (isPossiblyHidden(element) || ancestors.some(isPossiblyHidden)) return [];
  const text = normalizedLinkText(element.staticText);
  if (!genericLinkTexts.has(text)) return [];
  return [
    finding(
      document,
      element,
      'a11y-link-text-not-descriptive',
      `The link text "${text}" says nothing about where the link goes, and screen reader users often browse a list of links out of context. Use text that names the destination, or add an aria-label.`,
    ),
  ];
};

// `cc-number` keeps its hyphen; every other name is compared without separators so `given_name` and `givenName` match.
function isPersonalDataName(rawName: string | undefined): boolean {
  const name = (rawName ?? '').trim().toLowerCase();
  if (creditCardName.test(name)) return true;
  return personalDataNames.has(name.replaceAll(/[_\s-]/g, ''));
}

// A `name` that says nothing about the data must not hide an `id` that does, so either one may match.
function hasPersonalDataName(element: MarkupElement): boolean {
  const id = staticAttributeText(element, 'id');
  if (isPersonalDataName(staticAttributeText(element, 'name')) || isPersonalDataName(id)) return true;
  // A suffixed id such as emailControl needs an independent match from the Angular form binding.
  const field = id?.replace(/[-_]?control$/i, '').toLowerCase();
  if (!field || !isPersonalDataName(field)) return false;
  if (staticAttributeText(element, 'formcontrolname')?.toLowerCase() === field) return true;
  return element.attributes.some(({ value }) => value.kind === 'dynamic' && value.boundField?.toLowerCase() === field);
}

// A computed value that the field writes back as the user types (`value={email} onChange={…}`, `v-model`,
// `bind:value`) is form state that usually starts empty, not existing data.
function isControlledValue(element: MarkupElement, value: MarkupAttribute): boolean {
  return value.twoWayBinding === true || valueChangeHandlers.some((name) => hasAttribute(element, name));
}

// A blank value is an empty field to fill in; another computed value may hold existing data.
function hasExistingValue(element: MarkupElement): boolean {
  return ['value', 'defaultvalue'].some((name) => {
    const attribute = attributeNamed(element, name);
    if (attribute === undefined) return false;
    if (attribute.value.kind === 'static') return attribute.value.text.trim() !== '';
    return name === 'defaultvalue' || !isControlledValue(element, attribute);
  });
}

function isPersonalDataInput(element: MarkupElement): boolean {
  const type = attributeNamed(element, 'type');
  if (type?.value.kind === 'dynamic') return false;
  const typeText = type?.value.kind === 'static' ? type.value.text.trim().toLowerCase() : '';
  if (personalDataInputTypes.has(typeText)) return true;
  if (!textLikeInputTypes.has(typeText)) return false;
  return hasPersonalDataName(element);
}

const inputMissingAutocomplete: ElementRule = (element, context) => {
  if (element.tagName !== 'input' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  const autocomplete = attributeNamed(element, 'autocomplete');
  if (autocomplete?.value.kind === 'dynamic' || autocomplete?.value.text.trim() || hasAttribute(element, 'hidden'))
    return [];
  if (hasAttribute(element, 'disabled') || hasAttribute(element, 'readonly')) return [];
  // A field that already holds a value edits existing data, such as a settings or admin form, not the visitor's own details.
  if (hasExistingValue(element)) return [];
  if (!isPersonalDataInput(element) || formMayDisableAutocomplete(element, context)) return [];
  const result = finding(
    context.document,
    element,
    'a11y-input-missing-autocomplete',
    'This input asks for personal data but has no autocomplete, so browsers and assistive technology cannot fill it in for people who find typing hard. Add autocomplete with the matching token, such as autocomplete="email".',
  );
  if (isMessageAddress(element))
    result.contextualReason =
      'The field appears to address a message. Check whether it asks for the visitor’s own email.';
  return [result];
};

const elementRules: readonly ElementRule[] = [
  dataTableMissingHeaders,
  imgMissingAlt,
  buttonMissingName,
  buttonMissingType,
  nestedInteractive,
  clickableNonInteractive,
  invalidAria,
  invalidIdReference,
  svgImageMissingName,
  missingFormLabel,
  htmlMissingLang,
  htmlInvalidLang,
  iframeMissingTitle,
  ariaHiddenFocus,
  positiveTabindex,
  viewportZoomDisabled,
  linkTextNotDescriptive,
  mediaAutoplay,
  videoCaptionsReview,
  inputMissingAutocomplete,
  placeholderLinkAction,
  roleMissingChecked,
];

// `context.ancestors` is this same stack, so one array serves every element instead of a copy per element.
function checkElement(element: MarkupElement, context: RuleContext, stack: MarkupElement[], findings: Finding[]): void {
  if (
    !context.isJinja ||
    (!element.hasSpreadAttributes && !element.attributes.some(({ name }) => serverTemplateMarker.test(name)))
  ) {
    for (const rule of elementRules) {
      for (const finding of rule(element, context)) findings.push(finding);
    }
  }
  stack.push(element);
  for (const child of element.children) checkElement(child, context, stack, findings);
  stack.pop();
}

// An Angular template's `{{ }}` is an interpolation the element model already reads, not a server include.
function includesOtherTemplates(document: MarkupDocument): boolean {
  return (
    document.standaloneHtml === true &&
    (plainHtmlFile.test(document.file) || jinjaHtmlFile.test(document.file)) &&
    serverTemplateMarker.test(document.text)
  );
}

function checkMarkup(document: MarkupDocument): Finding[] {
  const stack: MarkupElement[] = [];
  const hasIncludedTemplates = includesOtherTemplates(document);
  const documentIds = plainHtmlFile.test(document.file)
    ? indexCompleteDocumentIds(document, hasIncludedTemplates)
    : undefined;
  const context: RuleContext = {
    document,
    ancestors: stack,
    ...formAndLabelTargets(document),
    includesOtherTemplates: hasIncludedTemplates,
    isJinja: jinjaHtmlFile.test(document.file),
    svgVisibility: new WeakMap(),
    documentIds,
    mediaDocumentIds: documentIds && !hasInlineEventHandlers(document) ? documentIds : undefined,
    isStaticHtml: plainHtmlFile.test(document.file) && !htmlScript.test(document.text),
    hasStylesheet: hasDocumentStylesheet(document),
    staticMediaDocument:
      document.standaloneHtml === true &&
      plainHtmlFile.test(document.file) &&
      !hasIncludedTemplates &&
      !hasPageScriptingOrStyles(document),
    hiddenLinkAncestors: new WeakMap(),
    svgLinkScopes: new WeakMap(),
  };
  const findings: Finding[] = [];
  for (const root of document.roots) checkElement(root, context, stack, findings);
  // Markup in a Svelte `{#if}` / `{#await}` or an Angular `@if` / `@switch` branch is conditional, so the heading walk
  // starts over at it instead of comparing exclusive branches.
  if (!context.includesOtherTemplates) {
    for (const root of document.roots) {
      for (const result of skippedHeadingFindings(document, root)) {
        markHtmlFixture(document, result);
        findings.push(result);
      }
    }
  }
  return findings;
}

export { checkMarkup, isKnownTabStop, mayPreventTabFocus, tabbableControls };
export type { ElementRule, RuleContext };
