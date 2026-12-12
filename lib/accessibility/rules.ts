// The accessibility rules over the shared element model; see markup.ts. Every rule favours silence: a spread, a dynamic
// value or a component may supply what the source does not show.
import path from 'node:path';
import { testPathKind, workspaceScopedPath } from '../shared/analysis/execution-context.js';
import type { Finding } from '../shared/types.js';
import { closestAttributeName, closestRoleName, validAttributeNames, validRoleNames } from './aria-tables.js';
import { wellFormedLanguageTag } from './language-tags.js';
import { jinjaHtmlFile } from './jinja-template.js';
import {
  attributeNamed,
  isOpaqueWrapper,
  keyboardHandlerNames,
  serverTemplateMarker,
  staticAttributeText,
} from './markup.js';
import { skippedHeadingFindings } from './heading-order.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';

import { formAndLabelTargets, formMayDisableAutocomplete, labelMayTargetId } from './form-context.js';
import type { FormContext } from './form-context.js';
import { buttonMissingName, nestedInteractive } from './native-interactive.js';
import { hasInlineEventHandlers, hasPageScriptingOrStyles, mediaAutoplay, videoCaptionsReview } from './media-rules.js';
import { placeholderLinkAction, roleMissingChecked } from './interaction-semantics.js';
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
  hiddenLinkAncestors: WeakMap<MarkupElement, boolean>;
  svgLinkScopes: WeakMap<MarkupElement, boolean>;
}

type ElementRule = (element: MarkupElement, context: RuleContext) => Finding[];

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
// A link needs a destination to be a link; an `<a id>` or `<a name>` is an anchor target, not something users browse.
const linkDestinationAttributes: readonly string[] = ['href', 'routerlink', 'to'];
// Text after the last word that does not change what the link says: "Read more?" and "click here!" are generic too.
const linkTextTrailingPunctuation = /[\s.,;:!?>→»…-]+$/g;
const htmlScript = /<script(?=[\s/>])/i;
// A branch of a Svelte `{#if}` / `{#await}` or an Angular `@if` renders instead of its sibling branch, which the element
// model does not show, so headings in such a file are not compared.
const exclusiveBranchMarker = /\{:(?:else|then|catch)\b|\}\s*@else\b/;

const tabbableControls = new Set(['button', 'select', 'textarea', 'input']);

function hasNonnegativeTabindex(text: string): boolean {
  return /^[\t\n\f\r ]*(?:\+?\d+|-0+)[\t\n\f\r ]*$/.test(text);
}

function isKnownTabStop(element: MarkupElement): boolean {
  const tabindex = attributeNamed(element, 'tabindex');
  if (tabindex && (tabindex.value.kind !== 'static' || !hasNonnegativeTabindex(tabindex.value.text))) return false;
  if (nonInteractiveTags.has(element.tagName) || element.tagName === 'canvas') return tabindex !== undefined;
  if (element.tagName === 'a') return tabindex !== undefined || staticAttributeText(element, 'href') !== undefined;
  if (!tabbableControls.has(element.tagName) || hasAttribute(element, 'disabled')) return false;
  if (element.tagName !== 'input') return true;
  const type = attributeNamed(element, 'type');
  return !type || (type.value.kind === 'static' && !['hidden', 'radio'].includes(type.value.text.trim().toLowerCase()));
}

function hasStaticAriaHidden(element: MarkupElement): boolean {
  return isStaticValue(element, 'aria-hidden', 'true');
}

function ariaHiddenFocus(element: MarkupElement, { document, ancestors }: RuleContext): Finding[] {
  if (!isKnownTabStop(element) || mayPreventTabFocus(element)) return [];
  if (!hasStaticAriaHidden(element) && !ancestors.some(hasStaticAriaHidden)) return [];
  if (ancestors.some(mayPreventTabFocus)) return [];
  return [
    finding(
      document,
      element,
      'a11y-aria-hidden-focus',
      'Keyboard users can tab to this control while aria-hidden removes it from the accessibility tree. Keep an interactive control exposed, or make hidden content inert.',
    ),
  ];
}

function hasAccessibleNameAttribute(element: MarkupElement): boolean {
  return hasAttribute(element, 'aria-label') || hasAttribute(element, 'aria-labelledby');
}

function isImageWithoutAlt(element: MarkupElement): boolean {
  if (element.tagName === 'input' && isStaticValue(element, 'type', 'image')) {
    const alt = attributeNamed(element, 'alt');
    return !alt || (alt.value.kind === 'static' && !alt.value.text.trim());
  }
  const isLinkedArea = element.tagName === 'area' && hasAttribute(element, 'href');
  return (element.tagName === 'img' || isLinkedArea) && !hasAttribute(element, 'alt');
}

const imgMissingAlt: ElementRule = (element, context) => {
  const { document, ancestors, mediaDocumentIds } = context;
  if (!element.isIntrinsic || element.hasSpreadAttributes || !isImageWithoutAlt(element)) return [];
  if (isHiddenFromAssistiveTechnology(element)) return [];
  if (maySupplyName(element, 'aria-label') || labelledByMaySupplyName(element, mediaDocumentIds)) return [];
  if (element.tagName === 'img' && maySupplyName(element, 'title')) return [];
  if (element.tagName === 'input') {
    if (hasAttribute(element, 'hidden') || ancestors.some(isPossiblyHidden)) return [];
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
  if (isPresentationalRole(element)) return [];
  const message =
    element.tagName === 'area'
      ? 'This image-map link has no alternative text. Add alt text that describes its destination.'
      : '<img> has no alt attribute, so screen readers announce its file name or nothing. Add alt text that says what it shows, or alt="" when it is purely decorative.';
  return [finding(document, element, 'a11y-img-missing-alt', message)];
};

// Only a button with its own click handler that the source shows inside a form (or tied to one by its form attribute)
// is reported: outside a form the default submit type does nothing, and a typeless button without a handler is usually
// the form's submit button on purpose.
const buttonMissingType: ElementRule = (element, { document, ancestors }) => {
  if (element.tagName !== 'button' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (hasAttribute(element, 'type') || !hasAttribute(element, 'onclick')) return [];
  // A computed `disabled` may be false, so only a written one means the button cannot be clicked.
  if (staticAttributeText(element, 'disabled') !== undefined) return [];
  const isInForm = hasAttribute(element, 'form') || ancestors.some((ancestor) => ancestor.tagName === 'form');
  if (!isInForm) return [];
  return [
    finding(
      document,
      element,
      'a11y-button-missing-type',
      'This <button> has a click handler but no type, so a click also submits its form. Add type="button" when the handler is all it should do, or type="submit" when it should submit.',
    ),
  ];
};

function canDelegateActivation(child: MarkupElement | undefined): boolean {
  if (
    !child ||
    isPossiblyHidden(child) ||
    hasAttribute(child, 'inert') ||
    isStaticValue(child, 'aria-disabled', 'true')
  )
    return false;
  const tabindex = attributeNamed(child, 'tabindex');
  return !tabindex || (tabindex.value.kind === 'static' && hasNonnegativeTabindex(tabindex.value.text));
}

const clickableNonInteractive: ElementRule = (element, { document, ancestors }) => {
  if (!element.isIntrinsic || !nonInteractiveTags.has(element.tagName) || element.hasSpreadAttributes) return [];
  if (!element.attributes.some(({ name, nonActivating }) => name === 'onclick' && !nonActivating)) return [];
  if (isPossiblyHidden(element)) return [];
  const role = attributeNamed(element, 'role');
  const hasKeyHandler = element.attributes.some(({ name }) => keyboardHandlerNames.has(name));
  if (role) {
    if (!isStaticValue(element, 'role', 'button')) return [];
    if (
      ancestors.some((ancestor) => !ancestor.isIntrinsic || ancestor.hasSpreadAttributes || isPossiblyHidden(ancestor))
    )
      return [];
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
  if (hasKeyHandler) return [];
  if (element.repeatsChildStateChange && canDelegateActivation(element.children[0])) {
    const review = finding(
      document,
      element,
      'a11y-clickable-non-interactive',
      'Verify that activating the child with a keyboard also clears the wrapper’s visual state.',
    );
    review.contextualReason = 'The wrapper and its only child both clear the same state used for styling.';
    return [review];
  }
  return [
    finding(
      document,
      element,
      'a11y-clickable-non-interactive',
      `A click handler on <${element.tagName}> cannot be reached or activated with a keyboard or announced by a screen reader. Use a <button>, or add a role, tabIndex and a key handler.`,
    ),
  ];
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
  const suggestion = closestRoleName(role.toLowerCase());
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

function mayKeepControlOutOfReach(element: MarkupElement): boolean {
  return mayPreventTabFocus(element) || isHiddenFromAssistiveTechnology(element);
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
      mayKeepControlOutOfReach(element) ||
      svgAncestorMayHide(ancestors, context.svgVisibility, mayKeepControlOutOfReach))
  )
    return true;
  return labelMayTargetId(id, context);
}

const missingFormLabel: ElementRule = (element, context) => {
  if (!needsFormLabel(element) || element.hasSpreadAttributes || context.hasDynamicLabelFor) return [];
  // A control the user and assistive technology never reach needs no label: a honeypot, a file input behind a button.
  if (hasAttribute(element, 'hidden') || isHiddenFromAssistiveTechnology(element) || isPresentationalRole(element))
    return [];
  // Visibility does not depend on this control having an ID or a different control having a label.
  if (context.staticMediaDocument && context.documentIds && context.ancestors.some(isHiddenInStaticHtml)) return [];
  if (context.includesOtherTemplates) return [];
  // A blank aria-label or title, or an aria-labelledby that names nothing, leaves the control unlabelled.
  if (
    ['aria-label', 'title'].some((name) => maySupplyName(element, name)) ||
    labelledByMaySupplyName(element, context.documentIds)
  )
    return [];
  if (hasLabelFromContext(element, context)) return [];
  return [
    finding(
      context.document,
      element,
      'a11y-missing-form-label',
      `<${element.tagName}> has no label, so screen readers announce it without saying what to enter. Wrap it in a <label>, point a <label for> at its id, or add aria-label.`,
    ),
  ];
};

const htmlMissingLang: ElementRule = (element, { document }) => {
  if (element.tagName !== 'html' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (staticAttributeText(element, 'lang')?.trim() === '' || !hasAttribute(element, 'lang')) {
    const result = finding(
      document,
      element,
      'a11y-html-missing-lang',
      'The <html> element has no lang, so screen readers guess the language and may read the page with the wrong pronunciation. Add lang with the page language, such as lang="en".',
    );
    if (plainHtmlFile.test(document.file)) {
      const scopedPath = path.isAbsolute(document.file)
        ? workspaceScopedPath(document.file)
        : normalizeSlashes(document.file);
      const kind = testPathKind(scopedPath);
      if (kind === 'fixture' && /(?:^|\/)(?:tests?|__tests__|specs?)\//i.test(scopedPath))
        result.contextualReason = 'HTML fixture for tests; verify whether this document is served to users.';
      else if (
        kind === 'test-directory' &&
        /<td\s[^>]*\bdata-t=/i.test(document.text) &&
        /<title>SheetJS Table Export<\/title>/i.test(document.text)
      )
        result.contextualReason = 'Spreadsheet data exported as an HTML table for a test.';
    }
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
  if (hasStaticAriaHidden(element)) return true;
  const hidden = staticAttributeText(element, 'hidden');
  // Hidden Until Found can be revealed without script. An entity in the raw attribute can encode that keyword.
  return (
    hidden !== undefined &&
    !hidden.includes('&') &&
    hidden.trim().toLowerCase() !== 'until-found' &&
    !hasAttribute(element, 'style')
  );
}

const iframeMissingTitle: ElementRule = (
  element,
  { document, ancestors, documentIds, mediaDocumentIds, staticMediaDocument },
) => {
  if (element.tagName !== 'iframe' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  const hiddenInNoscript =
    ancestors.some((ancestor) => ancestor.tagName === 'noscript') && hasHiddenInlineStyle(element, false);
  if (
    maySupplyName(element, 'title') ||
    maySupplyName(element, 'aria-label') ||
    labelledByMaySupplyName(element, mediaDocumentIds) ||
    isHiddenFromAssistiveTechnology(element) ||
    (staticMediaDocument && documentIds && (isHiddenInStaticHtml(element) || ancestors.some(isHiddenInStaticHtml))) ||
    // A stylesheet's !important rules can override normal inline declarations, except in hidden <noscript> trackers.
    hasHiddenInlineStyle(element, !staticMediaDocument) ||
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
  return text.replaceAll(/\s+/g, ' ').trim().toLowerCase().replaceAll(linkTextTrailingPunctuation, '');
}

const linkTextNotDescriptive: ElementRule = (element, { document, ancestors }) => {
  if (element.tagName !== 'a' || !element.isIntrinsic || element.hasSpreadAttributes) return [];
  if (element.staticText === undefined || hasAccessibleNameAttribute(element)) return [];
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
  return (
    isPersonalDataName(staticAttributeText(element, 'name')) || isPersonalDataName(staticAttributeText(element, 'id'))
  );
}

// A blank value is an empty field to fill in; a computed value may hold existing data.
function hasExistingValue(element: MarkupElement): boolean {
  return ['value', 'defaultvalue'].some((name) => {
    const attribute = attributeNamed(element, name);
    return attribute !== undefined && (attribute.value.kind === 'dynamic' || attribute.value.text.trim() !== '');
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
  return [
    finding(
      context.document,
      element,
      'a11y-input-missing-autocomplete',
      'This input asks for personal data but has no autocomplete, so browsers and assistive technology cannot fill it in for people who find typing hard. Add autocomplete with the matching token, such as autocomplete="email".',
    ),
  ];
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

function includesOtherTemplates(document: MarkupDocument): boolean {
  return (
    (plainHtmlFile.test(document.file) || jinjaHtmlFile.test(document.file)) && serverTemplateMarker.test(document.text)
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
  if (!context.includesOtherTemplates && !exclusiveBranchMarker.test(document.text)) {
    for (const root of document.roots) findings.push(...skippedHeadingFindings(document, root));
  }
  return findings;
}

export { checkMarkup, isKnownTabStop, mayPreventTabFocus, tabbableControls };
export type { ElementRule, RuleContext };
