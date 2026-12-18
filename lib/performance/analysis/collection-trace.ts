// Shared vocabulary of the collection-provenance trace: the result types, the size limits and the small
// helpers every classifier needs, kept apart from the recursive classifier so the helper modules can
// use them without importing it back.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import type { Expression, Node } from 'typescript';
import type { PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';

type CollectionSize = 'large' | 'bounded' | 'unknown';
// What a large collection was read from; database rows and request input are the proven N+1 sources.
type CollectionSource = 'database' | 'request' | 'http-response' | 'file';

interface CollectionProvenance {
  size: CollectionSize;
  reason: string;
  source?: CollectionSource;
}

// A traced value: `response` marks HTTP response data, which only counts once a list property is read.
// A bounded value carries `count`, an upper bound on its entries, so sums and products stay honest;
// `selfReferences` counts how often an accumulator's own value is spread back into it, and `growthFactor`
// is how many times over such copies multiply everything the accumulator holds.
interface Traced extends CollectionProvenance {
  response?: boolean;
  count?: number;
  selfReferences?: number;
  growthFactor?: number;
}

interface Trace {
  context: PerformanceRuleContext;
  steps: number;
  helperHops: number;
  parameterHops: number;
  visiting: Set<Node>;
}

const SMALL_COLLECTION_LIMIT = 100;
const BOUNDED_COLLECTION_REASON = `The collection is a small fixed set (at most ${SMALL_COLLECTION_LIMIT} entries), so repeated work stays small.`;

const UNKNOWN: Traced = { size: 'unknown', reason: 'origin not traced' };

const sizeRank: Record<CollectionSize, number> = { bounded: 0, unknown: 1, large: 2 };

function large(reason: string, source: CollectionSource | undefined): Traced {
  return source ? { size: 'large', reason, source } : { size: 'large', reason };
}

function bounded(reason: string, count: number, selfReferences = 0): Traced {
  if (count > SMALL_COLLECTION_LIMIT)
    return { size: 'unknown', reason: `${reason} may exceed ${SMALL_COLLECTION_LIMIT} entries` };
  return selfReferences ? { size: 'bounded', reason, count, selfReferences } : { size: 'bounded', reason, count };
}

// The widest part when any part is not bounded: one large part makes the whole large.
function widest(parts: readonly Traced[]): Traced {
  return parts.reduce((wide, part) => (sizeRank[part.size] > sizeRank[wide.size] ? part : wide));
}

// Bounded parts merged by `merge`, which receives every part's entry and self-reference counts.
function mergeBounded(parts: readonly Traced[], merge: (values: number[]) => number): Traced {
  if (parts.length === 0) return UNKNOWN;
  const wide = widest(parts);
  if (wide.size !== 'bounded') return wide;
  const count = merge(parts.map((part) => part.count ?? SMALL_COLLECTION_LIMIT));
  const selfReferences = merge(parts.map((part) => part.selfReferences ?? 0));
  return bounded(wide.reason, count, selfReferences);
}

// Alternatives, only one of which is taken: as large as the largest.
function combine(parts: readonly Traced[]): Traced {
  return mergeBounded(parts, (values) => values.reduce((largest, value) => Math.max(largest, value), -Infinity));
}

// Concatenations and additions: every part's entries end up in the whole.
function sum(parts: readonly Traced[]): Traced {
  return mergeBounded(parts, (values) => values.reduce((total, value) => total + value, 0));
}

// Nested repeats: each outer iteration runs every inner one.
function product(parts: readonly Traced[]): Traced {
  return mergeBounded(parts, (values) => values.reduce((total, value) => total * value, 1));
}

// The size a small numeric literal states, ignoring its sign; undefined for anything else.
function smallLiteralValue(node: Node | undefined): number | undefined {
  if (!node) return;
  const value = ts.skipOuterExpressions(node);
  const literal =
    ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.MinusToken ? value.operand : value;
  if (!ts.isNumericLiteral(literal)) return;
  const size = Number(literal.text);
  return size <= SMALL_COLLECTION_LIMIT ? size : undefined;
}

function smallLiteral(node: Node | undefined): boolean {
  return smallLiteralValue(node) !== undefined;
}

function stripExpression(expression: Expression): Expression {
  let current = expression;
  for (;;) {
    const skipped = ts.skipOuterExpressions(current);
    if (ts.isAwaitExpression(skipped)) current = skipped.expression;
    else return skipped;
  }
}

function symbolOf(node: Node, trace: Trace): SymbolAdapter | undefined {
  const { checker } = trace.context;
  const symbol =
    ts.isShorthandPropertyAssignment(node.parent) && node.parent.name === node
      ? checker.getShorthandAssignmentValueSymbol(node.parent)
      : checker.getSymbolAtLocation(node);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) return checker.getAliasedSymbol(symbol);
  return symbol;
}

function propertyNameText(node: Node | undefined): string | undefined {
  if (!node) return;
  if (ts.isIdentifier(node) || ts.isStringLiteralLike(node) || ts.isNumericLiteral(node)) return node.text;
}

export {
  BOUNDED_COLLECTION_REASON,
  SMALL_COLLECTION_LIMIT,
  UNKNOWN,
  bounded,
  combine,
  large,
  product,
  propertyNameText,
  smallLiteral,
  smallLiteralValue,
  stripExpression,
  sum,
  symbolOf,
};
export type { CollectionProvenance, CollectionSize, CollectionSource, Trace, Traced };
