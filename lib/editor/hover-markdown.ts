import { recipePreview } from '../shared/recipe-preview.js';
import { findingReview } from './finding-comparison.js';
import type { Comparison } from './types/comparison.js';
import type { FixExample } from './types/fix-example.js';

const sentenceEnds = '.!?';
const abbreviationEnd = /(?:^|[^\p{L}])(?:e\.g|i\.e)\.$/iu;

// Findings are written as short paragraphs; one sentence per line is easier to read in a tooltip.
// Code spans are kept whole, and a break needs a capital, backtick or parenthesis after the space,
// and never follows "e.g." or "i.e.", so "e.g. `x`" stays together.
function sentenceLines(text: string): string[] {
  const lines: string[] = [];
  let start = 0;
  let inCode = false;
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (character === '`') inCode = !inCode;
    else if (
      !inCode &&
      sentenceEnds.includes(character) &&
      !abbreviationEnd.test(text.slice(Math.max(0, index - 4), index + 1)) &&
      text[index + 1] === ' ' &&
      /[A-Z`(]/.test(text[index + 2] ?? '')
    ) {
      lines.push(text.slice(start, index + 1));
      start = index + 2;
    }
  }
  lines.push(text.slice(start));
  return lines.map((line) => line.trim()).filter(Boolean);
}

function readable(text: string): string {
  return text.split('\n').flatMap(sentenceLines).join('\n');
}

// The editor renders hovers as markdown; finding text is shown literally.
function escapeMarkdown(text: string): string {
  return text.replaceAll(/[\\`*_{}[\]()#+\-.!|<>~]/g, '\\$&');
}

function paragraphs(text: string): string {
  return readable(text).split('\n').map(escapeMarkdown).join('\n\n');
}

const previewWidth = 64;
const previewNote = 'Code wraps for display. Apply the fix to keep the original formatting.';
const manualFixNote = '_Manual fix — no one-click autofix is available for this finding._';

// Insert display breaks without dropping whitespace or altering the workspace edit.
function previewLines(code: string): { preview: string; wrapped: boolean } {
  const lines: string[] = [];
  let wrapped = false;
  for (const sourceLine of code.split(/\r?\n/)) {
    const line = sourceLine.replaceAll('\t', '    ');
    let start = 0;
    while (line.length - start > previewWidth) {
      wrapped = true;
      const prefix = line.slice(start, start + previewWidth);
      const separator = prefix.search(/[\s,;)](?=[^\s,;)]*$)/u) + 1;
      const width = /[\uD800-\uDBFF]$/u.test(prefix) ? previewWidth - 1 : previewWidth;
      const end = start + (separator >= previewWidth / 2 ? separator : width);
      lines.push(line.slice(start, end));
      start = end;
    }
    lines.push(line.slice(start));
  }
  return { preview: lines.join('\n'), wrapped };
}

function codeBlock(code: string, language: string): { markdown: string; adjusted: boolean } {
  const { preview, wrapped } = previewLines(code);
  const longestFence = Math.max(2, ...[...preview.matchAll(/`+/g)].map((match) => match[0].length));
  const fence = '`'.repeat(longestFence + 1);
  const label = /^[\w+.-]+$/u.test(language) ? language : '';
  return { markdown: fence + label + '\n' + preview + '\n' + fence, adjusted: wrapped };
}

function comparisonMarkdown(comparison: Comparison, example: FixExample | undefined, languageId: string): string[] {
  const before = codeBlock(comparison.before, languageId);
  const parts = ['**What to change**'];
  if (comparison.inline) parts.push(paragraphs(comparison.inline));
  parts.push(comparison.kind === 'source' ? '**Current code**' : '**Flagged line**', before.markdown);
  let adjusted = before.adjusted;
  if (comparison.kind !== 'review') {
    const replacementLanguage =
      comparison.language ?? (comparison.kind === 'source' ? languageId : (example?.language ?? languageId));
    const after = codeBlock(comparison.after, replacementLanguage);
    parts.push(
      comparison.kind === 'source' ? '**Suggested replacement**' : '**Illustrative replacement**',
      after.markdown,
    );
    adjusted ||= after.adjusted;
  }
  if (adjusted) parts.push(previewNote);
  return parts;
}

function hoverMarkdown(
  languageId: string,
  anchor: { ruleId: string; message: string; suggestion: unknown; fix?: unknown; suggestedRecipe?: string },
  docsHref: string | undefined,
  { example, comparison }: { example: FixExample | undefined; comparison: Comparison | undefined },
): string | undefined {
  const review = comparison ? undefined : findingReview(anchor.suggestion, example) || example?.inline;
  if (!comparison && !example && !anchor.message && !review) return;
  const ruleName = escapeMarkdown(anchor.ruleId);
  const title = docsHref ? '[' + ruleName + '](' + docsHref + ')' : ruleName;
  const parts = ['**' + title + '**', '**Why this was flagged**', paragraphs(anchor.message)];
  if (comparison) parts.push(...comparisonMarkdown(comparison, example, languageId));
  else if (example || review) {
    parts.push('**What to change**');
    if (review) parts.push(paragraphs(review));
    if (example) {
      const alternative = codeBlock(example.code, example.language);
      parts.push('**Illustrative replacement**', alternative.markdown);
      if (alternative.adjusted) parts.push(previewNote);
    }
  }
  const note = comparison ? comparison.note : example?.note;
  if (note) parts.push('**Follow-up**', paragraphs(note));
  if (!anchor.fix) {
    const preview = recipePreview(anchor.suggestedRecipe);
    if (preview) parts.push(`**Recipe** · Preview project-wide changes for review with \`${preview}\`.`);
    else if (comparison?.kind !== 'source') parts.push(manualFixNote);
  }
  return parts.join('\n\n');
}

export { hoverMarkdown, readable, sentenceLines };
