import { findingReview } from './finding-comparison.js';
import { sentenceLines } from './hover-markdown.js';
import type { Comparison } from './types/comparison.js';
import type { FixExample } from './types/fix-example.js';

const replacementSourceLimit = 1_024;
const firstCircledNumber = 0x2460;
const circledNumberCount = 20;
const stepSeparator = '  ';

function singleLineReplacement(comparison: Comparison | undefined): string | undefined {
  if (
    comparison?.kind !== 'source' ||
    comparison.before.includes('\n') ||
    comparison.after.length > replacementSourceLimit
  )
    return;
  // Generated explanation comments are useful in the full preview. Only show the replacement code inline.
  const lines = comparison.after.trim().split(/\r?\n/u);
  while (lines[0]?.trimStart().startsWith('//')) lines.shift();
  const [replacement] = lines;
  if (lines.length === 1 && replacement?.trim()) return replacement.trim();
}

function stepMarker(step: number): string {
  return step <= circledNumberCount ? String.fromCodePoint(firstCircledNumber + step - 1) : '(' + step + ')';
}

// An inlay hint is one line of plain text, so advice of several sentences reads as a single block. The first sentence
// says why the line was flagged; numbering the rest shows where each step starts.
function numberedSteps(advice: string): string {
  const { reason, steps } = adviceSentences(advice);
  return [reason, ...steps.map((step, index) => stepMarker(index + 1) + ' ' + step)].join(stepSeparator);
}

/** Either the code that replaces the line, or prose advice that is not yet split into sentences. */
type Recommendation = { replacement: string } | { advice: string };

function recommendationOf(
  anchor: { suggestion: unknown; message: string },
  comparison: Comparison | undefined,
  example: FixExample | undefined,
  currentLine: string | undefined,
): Recommendation {
  const replacement = comparison?.before.trim() === currentLine?.trim() ? singleLineReplacement(comparison) : undefined;
  if (replacement && replacement !== currentLine?.trim()) return { replacement };
  return {
    advice: findingReview(anchor.suggestion, example) || comparison?.inline || example?.inline || anchor.message,
  };
}

function recommendationText(recommendation: Recommendation): string {
  return 'replacement' in recommendation ? recommendation.replacement : numberedSteps(recommendation.advice);
}

/** The first sentence says why the line was flagged; the remaining sentences are the steps, as plain text. */
function adviceSentences(advice: string): { reason: string; steps: string[] } {
  const [reason = '', ...steps] = advice
    .split('\n')
    .flatMap(sentenceLines)
    .map((sentence) => findingReview(sentence, undefined));
  return { reason, steps: steps.filter(Boolean) };
}

function recommendationLabel(status: string, text: string, additional: number): string {
  const suffix = additional > 0 ? ' +' + additional : '';
  // Inlay labels stay on one logical line. The editor can soft-wrap them to fit its viewport.
  return status + ' · ' + findingReview(text, undefined) + suffix;
}

export { recommendationOf, recommendationText, recommendationLabel, adviceSentences };
export type { Recommendation };
