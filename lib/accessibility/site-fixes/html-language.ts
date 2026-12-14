import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';
import { wellFormedLanguageTag } from '../language-tags.js';
import { attributeNamed, serverTemplateMarker } from '../markup.js';
import { templateDocument } from '../template-elements.js';
import { isAngularTemplate } from '../template-file.js';
import { offsetOf } from './source-position.js';

const plainHtmlFile = /\.html?$/i;
const literalXmlLang = /^xml:lang\s*=\s*(?:(['"])([\s\S]*?)\1|([a-z0-9-]+)(?=[\s>]))/i;
// The markup model omits some directives. Require ordinary literal attributes in the original opening tag.
const literalHtmlOpening =
  /^<html(?:[\t\n\f\r ]+(?!(?:v-|x-|ng-|data-ng-|data-x-|data-bind\b))(?:xml:lang|[a-z][a-z0-9_-]*)(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"[^"<>{}$]*"|'[^'<>{}$]*'|[^\t\n\f\r "'=<>`{}$]+))?)*[\t\n\f\r ]*>/i;
const literalLocale = /^lang[\t\n\f\r ]*=[\t\n\f\r ]*(['"]?)([a-z]{2,3}_(?:[a-z]{2}|\d{3}))\1(?=[\t\n\f\r >])/i;

function htmlLanguageTarget({ finding, text, load }: SiteFixInput) {
  const { file, line, column } = finding;
  if (!file || line === undefined || column === undefined || !plainHtmlFile.test(file)) return;
  const entry = load(file);
  if (isAngularTemplate(entry?.absolute ?? file)) return;
  const source = text ?? entry?.text;
  if (source === undefined || serverTemplateMarker.test(source)) return;
  const { roots } = templateDocument(file, source, 'html');
  if (roots.length !== 1) return;
  const [html] = roots;
  if (html.tagName !== 'html' || html.line !== line || html.column !== column || html.hasSpreadAttributes) return;
  const openingOffset = offsetOf(source, line, column);
  if (openingOffset === undefined || !literalHtmlOpening.test(source.slice(openingOffset))) return;
  return { html, source, openingOffset };
}

function languageFix(input: SiteFixInput): FixResult | undefined {
  const target = htmlLanguageTarget(input);
  if (!target) return;
  const { html, source, openingOffset } = target;
  if (attributeNamed(html, 'lang')) return;
  const xmlLang = html.attributes.filter(({ name }) => name === 'xml:lang');
  if (xmlLang.length !== 1 || xmlLang[0].value.kind !== 'static') return;
  const attributeOffset = offsetOf(source, xmlLang[0].line, xmlLang[0].column);
  if (attributeOffset === undefined) return;
  const match = literalXmlLang.exec(source.slice(attributeOffset));
  const value = match?.[2] ?? match?.[3];
  if (value === undefined || value !== xmlLang[0].value.text || !wellFormedLanguageTag(value)) return;
  const quote = match?.[1] ?? '';

  const at = openingOffset + '<html'.length;
  return {
    edits: [{ start: at, end: at, text: ` lang=${quote}${value}${quote}` }],
    note: 'Verify the existing XML language declaration also names the primary language of this HTML document.',
    requiresReview: true,
  };
}

function languageSeparatorFix(input: SiteFixInput): FixResult | undefined {
  const target = htmlLanguageTarget(input);
  if (!target) return;
  const { html, source } = target;
  const lang = html.attributes.filter(({ name }) => name === 'lang');
  if (lang.length !== 1 || lang[0].value.kind !== 'static' || attributeNamed(html, 'xml:lang')) return;
  const offset = offsetOf(source, lang[0].line, lang[0].column);
  if (offset === undefined) return;
  const match = literalLocale.exec(source.slice(offset));
  if (!match || match[2] !== lang[0].value.text || !wellFormedLanguageTag(match[2].replace('_', '-'))) return;
  const start = offset + match[0].indexOf('_');
  return {
    edits: [{ start, end: start + 1, text: '-' }],
    note: 'Verify the language and region describe the current page content.',
    requiresReview: true,
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'a11y-html-missing-lang': languageFix,
  'a11y-html-invalid-lang': languageSeparatorFix,
};

export default builders;
