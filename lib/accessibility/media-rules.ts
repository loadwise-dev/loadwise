import type { Finding } from '../shared/types.js';
import { attributeNamed, staticAttributeText, walkElements } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { finding, hasAttribute, isCertainlyHidden, isPossiblyHidden, mayPreventTabFocus } from './rule-utilities.js';
import { decodeCharacterReferences } from './template-binding-scope.js';
import type { ElementRule, RuleContext } from './rules.js';

const stylesheetToken = /(?:^|[\t\n\f\r ])stylesheet(?=$|[\t\n\f\r ])/i;

function hasInlineEventHandlers(document: MarkupDocument): boolean {
  if (!/\bon[a-z][a-z0-9]*\s*=/i.test(document.text)) return false;
  for (const element of walkElements(document.roots)) {
    if (
      element.attributes.some(
        ({ name, value }) => /^on[a-z][a-z0-9]*$/.test(name) && (value.kind === 'dynamic' || !!value.text.trim()),
      )
    )
      return true;
  }
  return false;
}

function isStylesheetSource(element: MarkupElement): boolean {
  if (element.tagName === 'style') return true;
  if (element.tagName !== 'link') return false;
  const relation = attributeNamed(element, 'rel')?.value;
  if (!relation) return false;
  // Attribute values retain character references, which could encode the stylesheet token.
  return relation.kind === 'dynamic' || stylesheetToken.test(decodeCharacterReferences(relation.text));
}

/** The document holds a `<style>` element or a stylesheet link, whose `!important` rules can beat an inline style. */
function hasDocumentStylesheet(document: MarkupDocument): boolean {
  if (document.componentStyles) return true;
  if (!/<(?:style|link)(?=[\s/>])/i.test(document.text)) return false;
  for (const element of walkElements(document.roots)) if (isStylesheetSource(element)) return true;
  return false;
}

function hasPageScriptingOrStyles(document: MarkupDocument): boolean {
  if (!/<(?:script|style|link)(?=[\s/>])|\bon[a-z][\w-]*\s*=/i.test(document.text)) return false;
  for (const element of walkElements(document.roots)) {
    if (
      element.tagName === 'script' ||
      isStylesheetSource(element) ||
      element.attributes.some(
        ({ name, value }) => name.startsWith('on') && (value.kind === 'dynamic' || value.text.trim()),
      )
    )
      return true;
  }
  return false;
}

// HTML boolean attributes are on by being present. The JSX translator omits falsy literal autoplay props and keeps
// computed values dynamic, so only statically enabled autoplay is reported.
function isSwitchedOn(element: MarkupElement, name: string): boolean {
  return staticAttributeText(element, name) !== undefined;
}

const controlledAutoplayReview = 'Playback controls are present. Review whether the media should start by itself.';

function isControlledAutoplayReview({ ruleId, contextualReason }: Finding): boolean {
  return ruleId === 'a11y-media-autoplay' && contextualReason === controlledAutoplayReview;
}

function uncertainMediaMarkup(element: MarkupElement): boolean {
  return (
    element.tagName === 'noscript' ||
    isPossiblyHidden(element) ||
    mayPreventTabFocus(element) ||
    element.isConditional === true ||
    element.attributes.some(({ name, value }) => name.startsWith('on') || value.kind === 'dynamic')
  );
}

function hasStaticMediaSource(element: MarkupElement): boolean {
  // A src attribute takes precedence over child sources, even when its URL is empty.
  if (hasAttribute(element, 'src')) return Boolean(staticAttributeText(element, 'src')?.trim());
  return element.children.some(
    (child) => child.tagName === 'source' && !uncertainMediaMarkup(child) && staticAttributeText(child, 'src')?.trim(),
  );
}

function canReviewNativeMedia(element: MarkupElement, context: RuleContext): boolean {
  return (
    context.staticMediaDocument &&
    !uncertainMediaMarkup(element) &&
    !context.ancestors.some(uncertainMediaMarkup) &&
    isSwitchedOn(element, 'controls') &&
    hasStaticMediaSource(element)
  );
}

const mediaAutoplay: ElementRule = (element, context) => {
  const { document, ancestors } = context;
  if (!element.isIntrinsic || (element.tagName !== 'video' && element.tagName !== 'audio')) return [];
  if (element.hasSpreadAttributes || !isSwitchedOn(element, 'autoplay') || hasAttribute(element, 'muted')) return [];
  // Visible controls let the user pause it, and a player opened on request starts on purpose. Controls on a media
  // element that is hidden are not there to use.
  const hasUsableControls =
    hasAttribute(element, 'controls') && !isCertainlyHidden(element) && !ancestors.some(isCertainlyHidden);
  if (hasUsableControls) {
    if (
      !canReviewNativeMedia(element, context) ||
      element.attributes.filter(({ name }) => name === 'autoplay').length !== 1
    )
      return [];
    return [
      {
        ...finding(
          document,
          element,
          'a11y-media-autoplay',
          `This <${element.tagName}> starts playback automatically. Review whether the user should start playback with the supplied controls.`,
        ),
        contextualReason: controlledAutoplayReview,
      },
    ];
  }
  return [
    finding(
      document,
      element,
      'a11y-media-autoplay',
      `This <${element.tagName}> starts playing on its own with sound, which talks over screen readers and cannot be stopped easily. Remove autoplay, or add muted or visible controls.`,
    ),
  ];
};

function maySupplyCaptions(child: MarkupElement): boolean {
  if (!child.isIntrinsic || child.hasSpreadAttributes) return true;
  if (child.tagName !== 'track') return false;
  // Missing kind defaults to subtitles. Invalid values default to metadata.
  const kind = staticAttributeText(child, 'kind');
  return kind === undefined || ['captions', 'subtitles'].includes(decodeCharacterReferences(kind).toLowerCase());
}

const videoCaptionsReview: ElementRule = (element, context) => {
  if (element.tagName !== 'video' || !canReviewNativeMedia(element, context) || hasAttribute(element, 'muted'))
    return [];
  if (element.children.some(maySupplyCaptions)) return [];
  const { document } = context;
  return [
    {
      ...finding(
        document,
        element,
        'a11y-video-captions-review',
        'This video has no visible captions track. Review whether the media needs captions or already provides them.',
      ),
      contextualReason: 'Static markup cannot establish whether the video has speech, is silent, or embeds captions.',
    },
  ];
};

export {
  hasDocumentStylesheet,
  hasInlineEventHandlers,
  hasPageScriptingOrStyles,
  isControlledAutoplayReview,
  mediaAutoplay,
  videoCaptionsReview,
};
