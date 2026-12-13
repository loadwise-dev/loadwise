// numeric-array-default-sort: `sort()` or `toSorted()` without a comparator orders numbers as strings. The array and
// number type proofs live with the performance sort analysis, which this rule shares.
import { ts } from '../shared/analysis/compiler.js';
import { isMemberCall } from '../shared/analysis/ast-helpers.js';
import { checkDefaultNumericSort } from '../performance/collections/sort-extreme.js';
import { findingAt, isVendoredOrGenerated } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { Node, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

function checkDefaultNumericSorts(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (isVendoredOrGenerated(sourceFile, file)) return [];
  const findings: Finding[] = [];
  const report = (node: Node, ruleId: string, message: string, contextualReason?: string) => {
    findings.push({
      ...findingAt(sourceFile, file, node, ruleId, message),
      ...(contextualReason && { contextualReason }),
    });
  };
  walkNodes(sourceFile, (node: Node) => {
    if (!isMemberCall(node) || ts.isOptionalChain(node)) return;
    const method = node.expression.name.text;
    if (method === 'sort' || method === 'toSorted') checkDefaultNumericSort(node, { checker, report });
  });
  return findings;
}

export { checkDefaultNumericSorts };
