import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

export const predicates = new Set(['every', 'filter', 'find', 'findIndex', 'findLast', 'findLastIndex', 'some']);

export interface SourceWrites {
  bindings: Set<SymbolAdapter>;
  arrayMembers: Map<Node | SymbolAdapter, Set<string>>;
  globalPromiseProperty: boolean;
  raceWritten?: boolean;
  timerWritten?: boolean;
  thenTargets: Set<SymbolAdapter>;
}

export type GetSourceWrites = (sourceFile: SourceFile) => SourceWrites;
const sourceWritesByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, SourceWrites>>();
const aliasTargetsByChecker = new WeakMap<CheckerAdapter, WeakMap<Expression, Expression>>();

function constAliasTarget(expression: Expression, checker: CheckerAdapter): Expression {
  const start = unwrapExpression(expression);
  if (!ts.isIdentifier(start)) return start;
  let targets = aliasTargetsByChecker.get(checker);
  if (!targets) aliasTargetsByChecker.set(checker, (targets = new WeakMap()));

  let target: Expression = start;
  const visited = new Set<Expression>();
  while (ts.isIdentifier(target)) {
    if (visited.has(target)) return target;
    const cached = targets.get(target);
    if (cached) {
      target = cached;
      break;
    }
    const initializer = constInitializer(target, checker);
    if (!initializer) break;
    visited.add(target);
    target = initializer;
  }

  // Different call sites share initializer nodes. Cache that shared path instead of each occurrence.
  for (const alias of visited) if (alias !== start) targets.set(alias, target);
  return target;
}

function thisReceiverIdentity(target: Node): { receiver: Node; classSide?: 'static' | 'instance' } {
  let child = target;
  for (let parent = target.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isClassLike(parent)) {
      const staticMember =
        ts.isClassStaticBlockDeclaration(child) ||
        (ts.canHaveModifiers(child) &&
          ts.getModifiers(child)?.some(({ kind }) => kind === ts.SyntaxKind.StaticKeyword));
      return { receiver: parent, classSide: staticMember ? 'static' : 'instance' };
    }
    // Arrows inherit this. A non-class method or ordinary function binds its own this.
    if (ts.isFunctionLike(parent) && !ts.isArrowFunction(parent) && !ts.isClassLike(parent.parent))
      return { receiver: parent };
  }
  return { receiver: target.getSourceFile() };
}

export function arrayMemberIdentity(expression: Expression, name: string, checker: CheckerAdapter) {
  let target = constAliasTarget(expression, checker);
  // Static paths distinguish unrelated members on the same object and normalize dot and bracket access.
  const visited = new Set<Expression>();
  const path = [name];
  while (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) {
    const member = staticMemberName(target);
    if (!member || visited.has(target)) return;
    visited.add(target);
    path.push(member);
    target = constAliasTarget(target.expression, checker);
  }
  if (target.kind === ts.SyntaxKind.ThisKeyword) {
    const { receiver, classSide } = thisReceiverIdentity(target);
    if (classSide) path.push(classSide);
    return { receiver, path: JSON.stringify(path) };
  }
  const receiver = ts.isIdentifier(target) ? (checker.getSymbolAtLocation(target) ?? target) : target;
  return { receiver, path: JSON.stringify(path) };
}

function recordPromiseWrite(
  writes: SourceWrites,
  receiver: Expression,
  name: string | undefined,
  checker: CheckerAdapter,
): void {
  if (name === 'Promise' || name === 'setTimeout') {
    if (!isUnshadowedGlobal(constAliasTarget(receiver, checker), 'globalThis', checker)) return;
    if (name === 'Promise') writes.globalPromiseProperty = true;
    else writes.timerWritten = true;
  } else if (name === 'then') {
    const symbol = checker.getSymbolAtLocation(constAliasTarget(receiver, checker));
    if (symbol) writes.thenTargets.add(symbol);
  } else if (name === 'race') {
    const target = constAliasTarget(receiver, checker);
    writes.raceWritten ||=
      isUnshadowedGlobal(target, 'Promise', checker) ||
      !!checker
        .getTypeAtLocation(target)
        .getProperty('race')
        ?.declarations?.some(
          (declaration) =>
            ts.isInterfaceDeclaration(declaration.parent) &&
            declaration.parent.name.text === 'PromiseConstructor' &&
            isDefaultLibrary(checker, declaration.getSourceFile()),
        );
  }
}

function recordPropertyCall(call: CallExpression, writes: SourceWrites, checker: CheckerAdapter): void {
  if (call.arguments.length < 2 || !ts.isPropertyAccessExpression(call.expression)) return;
  const method = call.expression.name.text;
  const receiver = call.expression.expression;
  if (method === 'assign' && isUnshadowedGlobal(receiver, 'Object', checker)) {
    for (const source of call.arguments.slice(1)) {
      if (!ts.isObjectLiteralExpression(source)) continue;
      for (const property of source.properties)
        recordPromiseWrite(writes, call.arguments[0], staticPropertyName(property.name), checker);
    }
  } else if (
    (method === 'defineProperty' && isUnshadowedGlobal(receiver, 'Object', checker)) ||
    (method === 'set' && isUnshadowedGlobal(receiver, 'Reflect', checker))
  ) {
    const key = unwrapExpression(call.arguments[1]);
    if (ts.isStringLiteralLike(key)) recordPromiseWrite(writes, call.arguments[0], key.text, checker);
  }
}

export function sourceWriteLookup(checker: CheckerAdapter): GetSourceWrites {
  const writtenByFile = sourceWritesByChecker.get(checker) ?? new WeakMap<SourceFile, SourceWrites>();
  sourceWritesByChecker.set(checker, writtenByFile);
  return (sourceFile) => {
    const cached = writtenByFile.get(sourceFile);
    if (cached) return cached;
    // Textual order cannot establish runtime order across callbacks; any matching write makes the built-in uncertain.
    const writes: SourceWrites = {
      bindings: new Set(),
      arrayMembers: new Map(),
      globalPromiseProperty: false,
      thenTargets: new Set(),
    };
    walkNodes(sourceFile, (node) => {
      if (ts.isCallExpression(node)) return recordPropertyCall(node, writes, checker);
      if (ts.isIdentifier(node)) {
        if (!ts.isAssignmentTarget(node)) return;
        if (isUnshadowedGlobal(node, 'setTimeout', checker)) writes.timerWritten = true;
        const parent = node.parent;
        const symbol =
          ts.isShorthandPropertyAssignment(parent) && parent.name === node
            ? checker.getShorthandAssignmentValueSymbol(parent)
            : checker.getSymbolAtLocation(node);
        if (symbol) writes.bindings.add(symbol);
      } else if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
        const name = staticMemberName(node);
        if (!name || !ts.isAssignmentTarget(node)) return;
        if (!predicates.has(name)) return recordPromiseWrite(writes, node.expression, name, checker);
        const key = arrayMemberIdentity(node.expression, name, checker);
        if (!key) return;
        const members = writes.arrayMembers.get(key.receiver) ?? new Set<string>();
        members.add(key.path);
        writes.arrayMembers.set(key.receiver, members);
      }
    });
    writtenByFile.set(sourceFile, writes);
    return writes;
  };
}
