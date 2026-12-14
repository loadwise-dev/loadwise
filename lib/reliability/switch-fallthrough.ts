// Which values of a `switch` can be on a path through its cases, and what each of them holds there.
import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { isStableBinding } from './react-state-setter.js';
import { within } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { CaseBlock, Expression, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

// The value of a literal `case` label; `undefined` for `default` and anything computed.
type CaseValue = string | number | undefined;

// Whether a value takes the true side of a condition, when that can be decided.
type CaseGuard = (value: CaseValue) => boolean | undefined;

// A switched binding. Its value inside a `case` is its label only while nothing reassigns it.
interface Subject {
  symbol: object;
  declaration: Node | undefined;
  isStable: boolean;
  checker: CheckerAdapter;
}

function literalValue(expression: Node): CaseValue {
  const node = unwrapExpression(expression);
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isNumericLiteral(node)) return Number(node.text);
  if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.MinusToken) {
    const operand = literalValue(node.operand);
    return typeof operand === 'number' ? -operand : undefined;
  }
}

// An imported `const` is a live view of a binding that nothing can write.
function isImportedConst(symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (!(symbol.flags & ts.SymbolFlags.Alias)) return false;
  const declaration = checker.getAliasedSymbol(symbol).valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  return (declaration.parent.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const;
}

function switchSubject(caseBlock: CaseBlock, checker: CheckerAdapter): Subject | undefined {
  const expression = unwrapExpression(caseBlock.parent.expression);
  if (!ts.isIdentifier(expression)) return;
  const symbol = checker.getSymbolAtLocation(expression);
  if (!symbol) return;
  const isStable = isStableBinding(expression, checker) || isImportedConst(symbol, checker);
  return { symbol, declaration: symbol.declarations?.[0], checker, isStable };
}

// Whether every pass of `loop` takes the `switch` the same way: it compares one value, never written and declared outside
// the loop, with literals only.
function choosesAlikeOnEveryPass(caseBlock: CaseBlock, subject: Subject | undefined, loop: Node): boolean {
  if (!subject?.isStable || !subject.declaration) return false;
  // A binding declared inside the loop is a new one on each pass.
  if (within(subject.declaration, loop)) return false;
  return caseBlock.clauses.every(
    (clause) => ts.isDefaultClause(clause) || literalValue(clause.expression) !== undefined,
  );
}

function isSubject(node: Node, { symbol, checker }: Subject): boolean {
  return ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol;
}

function readsSubject(condition: Expression, subject: Subject): boolean {
  let isRead = false;
  walkNodes(condition, (node: Node) => {
    isRead ||= isSubject(node, subject);
  });
  return isRead;
}

// What `condition` says for each value of the subject. Only a comparison with a literal of the same type is decided;
// anything else is unknown. The condition is read once, however many values enter it.
function decisionOf(condition: Expression, subject: Subject): CaseGuard {
  const unknown = () => undefined;
  const node = unwrapExpression(condition);
  if (!subject.isStable || !ts.isBinaryExpression(node)) return unknown;
  const operands = [node.left, node.right].map((operand) => unwrapExpression(operand));
  const isSubjectOperand = operands.map((operand) => isSubject(operand, subject));
  if (!isSubjectOperand.includes(true)) return unknown;
  const literals = operands.map((operand) => literalValue(operand));
  const operator = node.operatorToken.kind;
  return (value) => {
    const [left, right] = literals.map((literal, side) => (isSubjectOperand[side] ? value : literal));
    if (left === undefined || right === undefined || typeof left !== typeof right) return;
    return compare(operator, left, right);
  };
}

function compare(operator: number, left: string | number, right: string | number): boolean | undefined {
  switch (operator) {
    case ts.SyntaxKind.EqualsEqualsToken:
    case ts.SyntaxKind.EqualsEqualsEqualsToken:
      return left === right;
    case ts.SyntaxKind.ExclamationEqualsToken:
    case ts.SyntaxKind.ExclamationEqualsEqualsToken:
      return left !== right;
    case ts.SyntaxKind.LessThanToken:
      return left < right;
    case ts.SyntaxKind.LessThanEqualsToken:
      return left <= right;
    case ts.SyntaxKind.GreaterThanToken:
      return left > right;
    case ts.SyntaxKind.GreaterThanEqualsToken:
      return left >= right;
    default:
      // Any other operator leaves the comparison unknown.
      return;
  }
}

// What a condition that reads the switched binding says for each value; `undefined` for any other condition.
function caseGuardOf(condition: Expression, subject: Subject | undefined): CaseGuard | undefined {
  return subject && readsSubject(condition, subject) ? decisionOf(condition, subject) : undefined;
}

// The same set is returned when no value is dropped, so that unchanged paths keep sharing it.
function keepValues(values: ReadonlySet<CaseValue>, isKept: (value: CaseValue) => boolean): ReadonlySet<CaseValue> {
  const kept = [...values].filter(isKept);
  return kept.length === values.size ? values : new Set(kept);
}

// The values that may take the `outcome` side of a condition.
function valuesInArm(guard: CaseGuard, values: ReadonlySet<CaseValue>, outcome: boolean) {
  return keepValues(values, (value) => guard(value) !== !outcome);
}

// The values shown to take it, which is what gets past a condition whose other side jumps away.
function valuesProvenFor(guard: CaseGuard, values: ReadonlySet<CaseValue>, outcome: boolean) {
  return keepValues(values, (value) => guard(value) === outcome);
}

// What runs on from one `case` into the next: the values that entered, and for each fact which of them carry it.
interface Fallthrough {
  values: Set<CaseValue>;
  holders: Map<object, Set<CaseValue>>;
}

// For each fact a `case` writes, the sets of values that were on the paths writing it.
type CaseWrites = Map<object, Set<ReadonlySet<CaseValue>>>;

function noFallthrough(): Fallthrough {
  return { values: new Set(), holders: new Map() };
}

// A value matching this label starts here, holding what had happened by the time it matched.
function enterClause({ values, holders }: Fallthrough, label: CaseValue, held: Set<object>) {
  values.add(label);
  for (const fact of held) {
    const holding = holders.get(fact);
    if (holding) holding.add(label);
    else holders.set(fact, new Set([label]));
  }
}

function removeStopped(holding: Set<CaseValue>, surviving: Set<CaseValue>) {
  for (const value of holding) if (!surviving.has(value)) holding.delete(value);
}

// `facts` and `surviving` are what the path off the end of the clause holds. A fact its statements wrote is held only
// by the values that could reach a write, besides those that already had it.
function leaveClause(
  { values, holders }: Fallthrough,
  facts: Set<object>,
  surviving: ReadonlySet<CaseValue>,
  written: CaseWrites,
): Fallthrough {
  const isNarrowed = surviving !== values;
  const next: Fallthrough = { values: isNarrowed ? new Set(surviving) : values, holders: new Map() };
  for (const fact of facts) {
    const writes = written.get(fact);
    const holding = holders.get(fact) ?? new Set(writes ? [] : values);
    for (const reaching of writes ?? []) for (const value of reaching) holding.add(value);
    if (isNarrowed) removeStopped(holding, next.values);
    if (holding.size > 0) next.holders.set(fact, holding);
  }
  return next;
}

export {
  caseGuardOf,
  choosesAlikeOnEveryPass,
  enterClause,
  leaveClause,
  literalValue,
  noFallthrough,
  switchSubject,
  valuesInArm,
  valuesProvenFor,
};
export type { CaseValue, CaseWrites, Fallthrough, Subject };
