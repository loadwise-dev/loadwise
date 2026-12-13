import {
  elementVisibility,
  labelledByMaySupplyName,
  styleMayHide,
  svgAncestorMayHide,
} from './document-reference-rules.js';
import { labelMayTargetId } from './form-context.js';
import { attributeNamed, staticAttributeText } from './markup.js';
import type { MarkupElement } from './markup.js';
import {
  contentSettingAttributes,
  finding,
  hasAttribute,
  isCertainlyHidden,
  isPossiblyHidden,
  isPresentationalRole,
  maySupplyName,
} from './rule-utilities.js';
import type { ElementRule, RuleContext } from './rules.js';

function isUncertainInteractiveMarkup(element: MarkupElement, allowsRenderedAsWritten = false): boolean {
  return (
    !element.isIntrinsic ||
    element.hasSpreadAttributes ||
    (element.isConditional === true && !(allowsRenderedAsWritten && element.rendersAsWritten)) ||
    ['iframe', 'slot', 'template'].includes(element.tagName)
  );
}

// Whether a button has a name does not depend on whether it renders, so a JSX branch or list item that renders as
// written is as certain as unconditional markup; only a template a component may fill in stays open.
function isUncertainNamingMarkup(element: MarkupElement): boolean {
  return isUncertainInteractiveMarkup(element, true);
}

function mayHideNamedMarkup(element: MarkupElement, svgVisibility: RuleContext['svgVisibility']): boolean {
  if (!element.rendersAsWritten) return elementVisibility(element, svgVisibility).mayHide;
  // isUncertainNamingMarkup already covers components, spreads and templates.
  return isPossiblyHidden(element) || styleMayHide(element);
}

function isOutsideButtonNamingTree(element: MarkupElement): boolean {
  return (
    staticAttributeText(element, 'inert') !== undefined ||
    staticAttributeText(element, 'popover') !== undefined ||
    (element.tagName === 'dialog' && !hasAttribute(element, 'open'))
  );
}

function hidesDetailsBranch(ancestor: MarkupElement, branch: MarkupElement): boolean {
  if (ancestor.tagName !== 'details' || hasAttribute(ancestor, 'open')) return false;
  if (branch.tagName !== 'summary') return true;
  // A component may render a summary before the first native summary in the source.
  const firstPossibleSummary = ancestor.children.find((child) => !child.isIntrinsic || child.tagName === 'summary');
  return firstPossibleSummary !== branch;
}

// Library and template attributes that render a button's text at runtime: PrimeNG `label`, Thymeleaf, AngularJS,
// Knockout and Fluent bindings. A label the rule cannot read is still a label.
const nameSupplyingAttributes: readonly string[] = [
  'label',
  'th:text',
  'th:utext',
  'data-th-text',
  'data-th-utext',
  'ng-bind',
  'ng-bind-html',
  'ng-bind-template',
  'data-ng-bind',
  'data-ng-bind-html',
  'data-ng-bind-template',
  'data-bind',
  'data-l10n-id',
];
// Custom Vue directives (`v-t`, `v-safe-html`), Svelte actions and `data-i18n*` keys can fill the element as well.
const nameSupplyingPrefixes: readonly string[] = ['v-', 'use:', 'data-i18n'];
// The native `translate` attribute only takes these values; anything else is an ngx-translate key.
const nativeTranslateValues: ReadonlySet<string> = new Set(['', 'yes', 'no']);

function mayRenderNameFromAttribute(element: MarkupElement): boolean {
  if (nameSupplyingAttributes.some((name) => maySupplyName(element, name))) return true;
  if (element.attributes.some(({ name }) => nameSupplyingPrefixes.some((prefix) => name.startsWith(prefix))))
    return true;
  const translate = attributeNamed(element, 'translate')?.value;
  return (
    translate !== undefined &&
    (translate.kind === 'dynamic' || !nativeTranslateValues.has(translate.text.trim().toLowerCase()))
  );
}

function maySupplyOwnName(element: MarkupElement, documentIds: RuleContext['documentIds']): boolean {
  return (
    ['aria-label', 'title'].some((name) => maySupplyName(element, name)) ||
    labelledByMaySupplyName(element, documentIds) ||
    ['children', 'dangerouslysetinnerhtml', ...contentSettingAttributes].some((name) => hasAttribute(element, name)) ||
    mayRenderNameFromAttribute(element)
  );
}

// Icon-font classes: Font Awesome (`fa`, its `fas`/`far`/`fab`/`fal`/`fad`/`fat` styles and `fa-*`), Bootstrap
// Icons, Material Design Icons, Glyphicons and any class with `icon` as a whole segment, not `lexicon` or `fare`.
const iconClassToken = /^(?:fa[bdlrst]?|fa-.+|bi|bi-.+|mdi|mdi-.+|glyphicon.*|(?:.*[-_])?icons?(?:[-_].*)?)$/i;

// An icon font draws its glyph with CSS, which gives a button no text: `<i class="fa fa-trash">` or an empty
// `<span class="icon">`. Any other empty span stays open, since CSS generated content can supply a name.
function isEmptyIconElement(element: MarkupElement, documentIds: RuleContext['documentIds']): boolean {
  if (isUncertainNamingMarkup(element) || !element.hasOnlyElementChildren || element.children.length) return false;
  if (maySupplyOwnName(element, documentIds)) return false;
  if (element.tagName === 'i') return true;
  const classes = staticAttributeText(element, 'class');
  return element.tagName === 'span' && !!classes?.split(/\s+/).some((token) => iconClassToken.test(token));
}

// `alt=""` marks an image as decorative, so it adds nothing to the button's name.
function isDecorativeImage(element: MarkupElement, documentIds: RuleContext['documentIds']): boolean {
  return (
    element.tagName === 'img' &&
    !isUncertainNamingMarkup(element) &&
    staticAttributeText(element, 'alt')?.trim() === '' &&
    !maySupplyOwnName(element, documentIds)
  );
}

const buttonMissingName: ElementRule = (element, context) => {
  const { document, ancestors, includesOtherTemplates, svgVisibility } = context;
  if (element.tagName !== 'button' || !element.hasOnlyElementChildren || includesOtherTemplates) return [];
  if (
    isUncertainNamingMarkup(element) ||
    mayHideNamedMarkup(element, svgVisibility) ||
    isOutsideButtonNamingTree(element) ||
    isPresentationalRole(element)
  )
    return [];
  if (
    svgAncestorMayHide(ancestors, svgVisibility, (ancestor) => mayHideNamedMarkup(ancestor, svgVisibility)) ||
    ancestors.some(
      (ancestor, index) =>
        isUncertainNamingMarkup(ancestor) ||
        isOutsideButtonNamingTree(ancestor) ||
        hidesDetailsBranch(ancestor, ancestors[index + 1] ?? element) ||
        ancestor.tagName === 'label',
    )
  )
    return [];
  if (maySupplyOwnName(element, context.documentIds)) return [];
  const id = attributeNamed(element, 'id');
  if (id && labelMayTargetId(id, context)) return [];
  // Markup inside a Svelte block is conditional down to every descendant, yet renders as written with its button.
  const isSilentChild = (child: MarkupElement) =>
    (!isUncertainNamingMarkup(child) && isCertainlyHidden(child)) ||
    isEmptyIconElement(child, context.documentIds) ||
    isDecorativeImage(child, context.documentIds);
  if (!element.children.every(isSilentChild)) return [];
  return [
    finding(
      document,
      element,
      'a11y-button-missing-name',
      'This button has no accessible name. Add text or a label that describes its action.',
    ),
  ];
};

function hasStaticHref(element: MarkupElement): boolean {
  return element.tagName === 'a' && !!staticAttributeText(element, 'href')?.trim();
}

const nestedInteractive: ElementRule = (element, { document, ancestors, includesOtherTemplates }) => {
  const isButton = element.tagName === 'button';
  if (!isButton && !hasStaticHref(element)) return [];
  if (
    includesOtherTemplates ||
    isUncertainInteractiveMarkup(element) ||
    isPossiblyHidden(element) ||
    ancestors.some((ancestor) => isUncertainInteractiveMarkup(ancestor) || isPossiblyHidden(ancestor))
  )
    return [];
  const outer = ancestors.findLast((ancestor) => (isButton ? hasStaticHref(ancestor) : ancestor.tagName === 'button'));
  if (!outer) return [];
  return [
    {
      ...finding(
        document,
        element,
        'a11y-nested-interactive',
        `A <${element.tagName}> is nested inside a <${outer.tagName}>. Separate the controls so each action has its own focus and activation behavior.`,
      ),
      related: [{ file: document.file, line: outer.line, column: outer.column }],
    },
  ];
};

export { buttonMissingName, nestedInteractive };
