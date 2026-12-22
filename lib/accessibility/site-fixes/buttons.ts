import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';
import { jinjaHtmlFile } from '../../shared/frontend-detect.js';

import { offsetOf } from './source-position.js';

const buttonTagOpening = '<button';
const typeAttribute = ' type="button"';
const tagNameCharacter = /[\w.:-]/;

function buttonTypeFix({ finding, text, load, node, sourceFile }: SiteFixInput): FixResult | undefined {
  const { file, line, column } = finding;
  if (line === undefined || column === undefined) return;
  if (file && jinjaHtmlFile.test(file)) return;
  const source = text ?? (typeof file === 'string' ? load(file)?.text : undefined);
  if (source === undefined) return;
  const start = offsetOf(source, line, column);
  if (start === undefined) return;
  const opening = source.slice(start, start + buttonTagOpening.length);
  const isHtml = typeof file === 'string' && /\.html?$/i.test(file);
  if ((isHtml ? opening.toLowerCase() : opening) !== buttonTagOpening) return;
  const tagNameEnd = start + buttonTagOpening.length;
  if (tagNameCharacter.test(source.charAt(tagNameEnd))) return;
  // Inline Angular markup shares its surrounding TypeScript string's delimiter.
  const inDoubleQuotes = node && sourceFile && source[node.getStart(sourceFile)] === '"';
  const attribute = inDoubleQuotes ? " type='button'" : typeAttribute;
  return {
    edits: [{ start: tagNameEnd, end: tagNameEnd, text: attribute }],
    note: 'type="button" stops the button from submitting its form; a button meant to submit the form needs type="submit" instead.',
    requiresReview: true,
  };
}

const builders: Record<string, SiteFixBuilder> = { 'a11y-button-missing-type': buttonTypeFix };

export default builders;
