import { lineStartsOf } from '../../shared/fix/fix-hunks.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { outputCapTarget } from '../request/llm-max-tokens.js';
import { addProperty, ancestor, editableOptionsLiteral, hasCommentBetween, ts } from './helpers.js';
import type { CallExpression, Node } from 'typescript';
import type { Finding, FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';

function previewBudget(finding: Finding) {
  const budget = finding.configuredOutputBudget;
  const key = finding.outputCapKey;
  if (typeof budget !== 'number' || !Number.isSafeInteger(budget) || budget < 1) return;
  if (key === 'max_completion_tokens' || key === 'max_output_tokens') return { budget, key };
}

function findOutputCapCall(node: Node, offset: number, key: string): CallExpression | undefined {
  let match: CallExpression | undefined;
  for (let call = ancestor(node, ts.isCallExpression); call; call = ancestor(call.parent, ts.isCallExpression)) {
    const start = call.getStart();
    if (start < offset) break;
    if (start !== offset || outputCapTarget(call)?.key !== key) continue;
    // Fluent chains can make two calls with the same shape share the report position.
    if (match) return;
    match = call;
  }
  return match;
}

function tokenBudget({ finding, node, sourceFile, text }: SiteFixInput): FixResult | undefined {
  const preview = previewBudget(finding);
  const { line, column } = finding;
  if (!preview || !node || !sourceFile || text === undefined || line === undefined || column === undefined) return;
  const start = lineStartsOf(text)[line - 1];
  if (start === undefined) return;
  const offset = start + column - 1;
  const call = findOutputCapCall(node, offset, preview.key);
  const options = editableOptionsLiteral(call?.arguments[0]);
  if (!options) return;
  if (
    options.properties.some((property) => ts.isSpreadAssignment(property) || ts.isComputedPropertyName(property.name))
  )
    return;
  for (const cap of ['max_tokens', 'max_completion_tokens', 'max_output_tokens']) {
    if (effectiveProperty(options, cap, { guardSpreadGetters: true }) !== undefined) return;
  }
  const trailingTrivia = options.properties.at(-1)?.end ?? options.getStart();
  if (hasCommentBetween(text, trailingTrivia, options.end)) return;
  return {
    edits: [addProperty(options, `${preview.key}: ${preview.budget}`, text)],
    note: `Sets ${preview.key} to ${preview.budget} tokens. Review the feature’s truncation behavior before applying it.`,
    requiresExplicitSelection: true,
  };
}

export default {
  'llm-call-without-max-tokens': Object.assign(tokenBudget, {
    canPreview: (finding: Finding) => previewBudget(finding) !== undefined,
  }),
} satisfies Record<string, SiteFixBuilder>;
