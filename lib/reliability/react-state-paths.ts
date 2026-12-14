// The paths running code can take: what each one holds, and where a jump carries it.
import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { isLoopStatement } from './react-state-setter.js';
import type { CaseValue } from './switch-fallthrough.js';
import type { IterationStatement, Node } from 'typescript';

// What a path has changed so far, and which values of the running `switch` can be on it.
interface Path {
  facts: Set<object>;
  entries: ReadonlySet<CaseValue>;
  carry?: ContinueCarry[];
}

// The original state values still bound at a `continue` and the stable guards that led to it.
interface ContinueCarry {
  facts: ReadonlySet<object>;
  guards: ReadonlyMap<object, boolean>;
}

type JumpKind = 'break' | 'continue' | 'return' | 'throw';

// A `continue` of `loop` taken for values that never get past `switchStatement`, which chooses alike on every pass.
interface ConfinedContinue {
  loop: Node;
  switchStatement: Node;
  values: ReadonlySet<CaseValue>;
}

// `return` and `throw` have no target statement. A confined `continue` waits apart from the others of its loop.
type ExitTarget = Node | ConfinedContinue | undefined;

interface Jump {
  kind: JumpKind;
  target: ExitTarget;
}

// A `switch` being left: the values from outside it, and for each target the sets of its values that paths left with.
interface SwitchBoundary {
  statement: Node;
  outerEntries: ReadonlySet<CaseValue>;
  valuesLeaving: Map<ExitTarget, Set<ReadonlySet<CaseValue>>>;
  lostPossibleValues?: boolean;
}

// The paths that have jumped and not yet arrived, joined for each place they are going.
interface Exits extends Record<JumpKind, Map<ExitTarget, Path>> {
  boundary: SwitchBoundary | undefined;
}

const jumpKinds = ['break', 'continue', 'return', 'throw'] as const;

function noExits(boundary?: SwitchBoundary): Exits {
  return { break: new Map(), continue: new Map(), return: new Map(), throw: new Map(), boundary };
}

// Sets of entry values are shared rather than copied while they agree, as a `switch` can accumulate many.
function joinPaths(paths: Path[]): Path {
  const facts = new Set(paths.flatMap((path) => [...path.facts]));
  const [first, ...others] = new Set(paths.map((path) => path.entries));
  const entries = first && others.length === 0 ? first : new Set(paths.flatMap((path) => [...path.entries]));
  return { facts, entries };
}

// The values of a `switch` mean nothing to a path that has left it, so it takes the ones from outside and its own set is
// only noted. Joining the paths of many cases then copies none of their values. A jump that stays inside keeps them.
function leaveBoundary(boundary: SwitchBoundary, target: ExitTarget, path: Path): Path {
  const { statement, outerEntries, valuesLeaving } = boundary;
  const destination = target && 'switchStatement' in target ? target.loop : target;
  if (destination && !(destination.pos <= statement.pos && statement.end <= destination.end)) return path;
  const noted = valuesLeaving.get(target);
  if (noted) noted.add(path.entries);
  else valuesLeaving.set(target, new Set([path.entries]));
  return { ...path, entries: outerEntries };
}

function addExit(exits: Exits, { kind, target }: Jump, path: Path) {
  const arriving = exits.boundary ? leaveBoundary(exits.boundary, target, path) : path;
  const waiting = exits[kind].get(target);
  if (!waiting) {
    exits[kind].set(target, arriving);
    return;
  }
  const joined = joinPaths([waiting, arriving]);
  // Each explicit continue contributes one set of facts and guards, even when the exit facts can be joined.
  joined.carry = waiting.carry ?? arriving.carry;
  if (waiting.carry && arriving.carry) for (const carry of arriving.carry) waiting.carry.push(carry);
  exits[kind].set(target, joined);
}

function takeExit(exits: Exits, { kind, target }: Jump): Path | undefined {
  const path = exits[kind].get(target);
  exits[kind].delete(target);
  return path;
}

function exitPaths(exits: Exits): Path[] {
  return jumpKinds.flatMap((kind) => [...exits[kind].values()]);
}

function forwardExits(from: Exits, to: Exits, carried: (path: Path) => Path) {
  for (const kind of jumpKinds) for (const [target, path] of from[kind]) addExit(to, { kind, target }, carried(path));
}

function jumpOf(node: Node): Jump | undefined {
  if (ts.isReturnStatement(node)) return { kind: 'return', target: undefined };
  if (ts.isThrowStatement(node)) return { kind: 'throw', target: undefined };
  const isBreak = ts.isBreakStatement(node);
  if (!isBreak && !ts.isContinueStatement(node)) return;
  const label = node.label?.text;
  let target = ts.findAncestor(node.parent, (ancestor) => {
    if (label !== undefined) return ts.isLabeledStatement(ancestor) && ancestor.label.text === label;
    return isLoopStatement(ancestor) || (isBreak && ts.isSwitchStatement(ancestor));
  });
  // `continue label` starts the next pass of the loop that the label names.
  while (!isBreak && target && ts.isLabeledStatement(target)) target = target.statement;
  return { kind: isBreak ? 'break' : 'continue', target };
}

function mayRepeat(loop: IterationStatement): boolean {
  if (ts.isDoStatement(loop)) return unwrapExpression(loop.expression).kind !== ts.SyntaxKind.FalseKeyword;
  // A literal list with at most one element has no later pass.
  if (!ts.isForOfStatement(loop)) return true;
  const list = unwrapExpression(loop.expression);
  return !ts.isArrayLiteralExpression(list) || list.elements.length > 1 || list.elements.some(ts.isSpreadElement);
}

function replaceFacts(target: Set<object>, next: ReadonlySet<object>) {
  target.clear();
  for (const member of next) target.add(member);
}

export { addExit, exitPaths, forwardExits, joinPaths, jumpOf, mayRepeat, noExits, replaceFacts, takeExit };
export type { ConfinedContinue, Exits, Path, SwitchBoundary };
