import { ts } from '../../shared/analysis/compiler.js';
import { isLoopStatement } from '../../shared/analysis/ast-helpers.js';
import type { BreakStatement, CallExpression, ContinueStatement, IfStatement, Node, Statement } from 'typescript';
import type { RepeatOwner } from '../types/repeat-owner.js';

function isBreakTarget(node: Node): boolean {
  return isLoopStatement(node) || ts.isSwitchStatement(node);
}

// A break leaves the scanned loop unless its lexical target sits inside it.
function breaksOutOf(statement: BreakStatement, owner: Node): boolean {
  const label = statement.label?.text;
  for (let node = statement.parent; node && node !== owner; node = node.parent) {
    const isTarget = label ? ts.isLabeledStatement(node) && node.label.text === label : isBreakTarget(node);
    if (isTarget) return false;
  }
  return true;
}

function continuesOutside(statement: ContinueStatement, owner: RepeatOwner): boolean {
  const label = statement.label?.text;
  if (!label) return false;
  let inside = true;
  for (let node = statement.parent; node && !ts.isFunctionLike(node); node = node.parent) {
    if (node === owner) inside = false;
    if (!ts.isLabeledStatement(node) || node.label.text !== label) continue;
    let target = node.statement;
    while (ts.isLabeledStatement(target)) target = target.statement;
    return !inside && target !== owner;
  }
  return false;
}

const catchFallsThrough = 1;
const catchHandlesItem = 2;
const catchExitsLoop = 4;
const catchThrows = 8;

function withFinally(flow: number, finalizer: Statement | undefined, owner: RepeatOwner): number {
  if (!finalizer) return flow;
  const finalFlow = itemFailureFlow(finalizer, owner);
  return (finalFlow & ~catchFallsThrough) | (finalFlow & catchFallsThrough ? flow : 0);
}

function conditionalFailureFlow(statement: IfStatement, owner: RepeatOwner): number {
  const condition = ts.skipOuterExpressions(statement.expression);
  const otherwise = statement.elseStatement ? itemFailureFlow(statement.elseStatement, owner) : catchFallsThrough;
  if (condition.kind === ts.SyntaxKind.FalseKeyword) return otherwise;
  const branch = itemFailureFlow(statement.thenStatement, owner);
  return condition.kind === ts.SyntaxKind.TrueKeyword ? branch : branch | otherwise;
}

function itemFailureFlow(statement: Statement, owner: RepeatOwner): number {
  if (ts.isBlock(statement)) {
    let flow = catchFallsThrough;
    for (const child of statement.statements) {
      if (!(flow & catchFallsThrough)) break;
      flow = (flow & ~catchFallsThrough) | itemFailureFlow(child, owner);
    }
    return flow;
  }
  if (ts.isIfStatement(statement)) return conditionalFailureFlow(statement, owner);
  if (ts.isTryStatement(statement)) {
    const body = itemFailureFlow(statement.tryBlock, owner);
    const caught =
      statement.catchClause && body & catchThrows
        ? (body & ~catchThrows) | itemFailureFlow(statement.catchClause.block, owner)
        : body;
    return withFinally(caught, statement.finallyBlock, owner);
  }
  if (ts.isThrowStatement(statement)) return catchThrows;
  if (ts.isReturnStatement(statement)) return ts.isFunctionLike(owner) ? catchHandlesItem : catchExitsLoop;
  if (ts.isBreakStatement(statement)) return breaksOutOf(statement, owner) ? catchExitsLoop : catchFallsThrough;
  if (ts.isContinueStatement(statement)) return continuesOutside(statement, owner) ? catchExitsLoop : catchHandlesItem;
  return catchFallsThrough;
}

function hasItemFailureOutcome(call: CallExpression, owner: RepeatOwner | undefined, outcomes: number): boolean {
  if (!owner) return false;
  for (let node: Node | undefined = call; node && node !== owner; node = node.parent) {
    const statement: Node | undefined = node.parent;
    if (!statement || !ts.isTryStatement(statement) || statement.tryBlock !== node) continue;
    const caught = statement.catchClause ? itemFailureFlow(statement.catchClause.block, owner) : catchThrows;
    const flow = withFinally(caught, statement.finallyBlock, owner);
    if (flow & outcomes) return true;
    if (!(flow & catchThrows)) return false;
  }
  return false;
}

// A possible handled failure keeps item guidance, even if other paths stop the loop.
function isolatesEachItem(call: CallExpression, owner: RepeatOwner | undefined): boolean {
  return hasItemFailureOutcome(call, owner, catchFallsThrough | catchHandlesItem);
}

// Returning or breaking after catching a failure may still let an outer transaction commit.
function catchesItemFailure(call: CallExpression, owner: RepeatOwner): boolean {
  return hasItemFailureOutcome(call, owner, catchFallsThrough | catchHandlesItem | catchExitsLoop);
}

export { breaksOutOf, catchesItemFailure, isBreakTarget, isolatesEachItem };
