// Groups the published findings of a document by flagged line, for the inlay hints and for the
// structured `loadwise/recommendations` request.
import type { InlayHint, Position, Range } from 'vscode-languageserver';
import { currentIssueRange, examplesFor, fixLabel } from './diagnostics.js';
import type { PublishedFinding } from './diagnostics.js';
import { rangeContains } from './editor-document.js';
import type { EditorDocument } from './editor-document.js';
import { hoverMarkdown } from './hover-markdown.js';
import {
  adviceSentences,
  recommendationLabel,
  recommendationOf,
  recommendationText,
  type Recommendation,
} from './inline-recommendation.js';

interface LineRecommendation {
  position: Position;
  recommendation: Recommendation;
  ruleIds: Set<string>;
  sections: Set<string>;
  findingCount: number;
  fixes: PublishedFinding[];
}

interface RecommendationRow {
  line: number;
  ruleIds: string[];
  /** The same text as the inlay label's status: Manual fix, Quick Fix, Tab to fix, Review fix or Tab to review. */
  status: string;
  /** The code that replaces the line; empty when the recommendation is prose. */
  replacement: string;
  reason: string;
  steps: string[];
  otherFindings: number;
}

/** One row per flagged line, in line order. Without a visible range the whole document is covered. */
function recommendationsByLine(
  document: EditorDocument,
  entries: readonly PublishedFinding[],
  root: string,
  visible?: Range,
): LineRecommendation[] {
  const byLine = new Map<number, LineRecommendation>();
  for (const entry of entries) {
    const issue = currentIssueRange(document, entry, root);
    if (!issue || issue.start.line >= document.lineCount) continue;
    const line = issue.start.line;
    const position = { line, character: document.lineAt(line).text.length };
    const existing = byLine.get(line);
    if (!existing && visible && !rangeContains(visible, position)) continue;
    const details = examplesFor(document, issue, entry.anchor);
    const recommendation = recommendationOf(
      entry.anchor,
      details.comparison,
      details.example,
      document.isDirty ? undefined : document.lineAt(line).text,
    );
    if (!recommendationText(recommendation)) continue;
    // Only ranged inlay hints need a tooltip. Comment boxes render the structured rows directly.
    const markdown =
      visible && hoverMarkdown(document.languageId, entry.anchor, entry.diagnostic.codeDescription?.href, details);
    if (visible && !markdown) continue;
    const row = existing ?? {
      position,
      recommendation,
      ruleIds: new Set<string>(),
      sections: new Set<string>(),
      findingCount: 0,
      fixes: [],
    };
    row.findingCount++;
    row.ruleIds.add(entry.anchor.ruleId);
    if (markdown) row.sections.add(markdown);
    if (entry.anchor.fix) {
      // A single Tab action must describe the actual fix, even if a manual finding arrived first.
      if (!row.fixes.length) row.recommendation = recommendation;
      row.fixes.push(entry);
    }
    if (!existing) byLine.set(line, row);
  }
  return [...byLine.values()].sort((left, right) => left.position.line - right.position.line);
}

function inlayHints(
  document: EditorDocument,
  entries: readonly PublishedFinding[],
  visible: Range,
  root: string,
  tabAutofix = false,
): InlayHint[] {
  return recommendationsByLine(document, entries, root, visible).map(
    ({ position, recommendation, sections, findingCount, fixes }) => ({
      position,
      label: recommendationLabel(fixLabel(fixes, tabAutofix), recommendationText(recommendation), findingCount - 1),
      paddingLeft: true,
      paddingRight: true,
      tooltip: { kind: 'markdown', value: [...sections].join('\n\n---\n\n') },
    }),
  );
}

/** The structured form of the recommendation boxes: the reason and steps as plain text, or the replacement code. */
function recommendationRows(
  document: EditorDocument,
  entries: readonly PublishedFinding[],
  root: string,
  tabAutofix: boolean,
): RecommendationRow[] {
  return recommendationsByLine(document, entries, root).map(
    ({ position, recommendation, ruleIds, findingCount, fixes }) => {
      const prose = 'advice' in recommendation ? adviceSentences(recommendation.advice) : { reason: '', steps: [] };
      return {
        line: position.line,
        ruleIds: [...ruleIds],
        status: fixLabel(fixes, tabAutofix),
        replacement: 'replacement' in recommendation ? recommendation.replacement : '',
        ...prose,
        otherFindings: findingCount - 1,
      };
    },
  );
}

export { inlayHints, recommendationRows };
export type { RecommendationRow };
