import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, staticMemberName, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { walkNodes } from '../../reliability/walk.js';
import { findRepeatOwner, outerExpression, standardInterface } from './repeated.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { CallExpression, NewExpression, Node, SourceFile, Statement } from 'typescript';

const overwritten = new WeakMap<CheckerAdapter, WeakMap<SourceFile, boolean>>();
const fixedRegExpRuleId = 'js-fixed-regexp-in-loop';
const matchMethods = new Set(['test', 'exec']);
const maxPatternLength = 1_024;

function memberReceiver(node: Node, name: string): Node | undefined {
  const access = ts.skipOuterExpressions(node);
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  if (staticMemberName(access) === name) return ts.skipOuterExpressions(access.expression);
}

function isGlobalRegExpMember(node: Node, checker: CheckerAdapter): boolean {
  const receiver = memberReceiver(node, 'RegExp');
  return !!receiver && isUnshadowedGlobal(receiver, 'globalThis', checker);
}

function isRegExpPrototype(node: Node, checker: CheckerAdapter): boolean {
  const constructor = memberReceiver(node, 'prototype');
  return (
    !!constructor && (isUnshadowedGlobal(constructor, 'RegExp', checker) || isGlobalRegExpMember(constructor, checker))
  );
}

function definesRegExpProperty(node: CallExpression, checker: CheckerAdapter): boolean {
  if (node.arguments.length !== 3) return false;
  const receiver = memberReceiver(node.expression, 'defineProperty');
  if (
    !receiver ||
    (!isUnshadowedGlobal(receiver, 'Object', checker) && !isUnshadowedGlobal(receiver, 'Reflect', checker))
  )
    return false;
  const target = ts.skipOuterExpressions(node.arguments[0]);
  const property = ts.skipOuterExpressions(node.arguments[1]);
  if (!ts.isStringLiteralLike(property)) return false;
  if (property.text === 'RegExp') return isUnshadowedGlobal(target, 'globalThis', checker);
  return matchMethods.has(property.text) && isRegExpPrototype(target, checker);
}

function assignsRegExpProperty(node: CallExpression, checker: CheckerAdapter): boolean {
  const receiver = memberReceiver(node.expression, 'assign');
  if (!receiver || !isUnshadowedGlobal(receiver, 'Object', checker)) return false;
  const [target, ...sources] = node.arguments;
  if (!target) return false;
  const destination = ts.skipOuterExpressions(target);
  const isGlobal = isUnshadowedGlobal(destination, 'globalThis', checker);
  if (!isGlobal && !isRegExpPrototype(destination, checker)) return false;
  return sources.some((source) => {
    const properties = ts.skipOuterExpressions(source);
    return (
      ts.isObjectLiteralExpression(properties) &&
      properties.properties.some((property) => {
        const name = staticPropertyName(property.name);
        return name !== undefined && (isGlobal ? name === 'RegExp' : matchMethods.has(name));
      })
    );
  });
}

function writesRegExp(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isCallExpression(node)) return definesRegExpProperty(node, checker) || assignsRegExpProperty(node, checker);
  if (ts.isIdentifier(node))
    return node.text === 'RegExp' && ts.isAssignmentTarget(node) && isUnshadowedGlobal(node, 'RegExp', checker);
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return false;
  const member = staticMemberName(node);
  if (!member || !ts.isAssignmentTarget(node)) return false;
  if (member === 'RegExp') return isGlobalRegExpMember(node, checker);
  return matchMethods.has(member) && isRegExpPrototype(node.expression, checker);
}

function rewritesRegExp(source: SourceFile, checker: CheckerAdapter): boolean {
  let byFile = overwritten.get(checker);
  if (!byFile) {
    byFile = new WeakMap();
    overwritten.set(checker, byFile);
  }
  const known = byFile.get(source);
  if (known !== undefined) return known;
  let rewritten = false;
  walkNodes(source, (node) => {
    rewritten = writesRegExp(node, checker);
    return rewritten;
  });
  byFile.set(source, rewritten);
  return rewritten;
}

function validStatelessFlags(flags: string): boolean {
  return (
    /^[dimsuv]*$/.test(flags) && new Set(flags).size === flags.length && !(flags.includes('u') && flags.includes('v'))
  );
}

function validPattern(pattern: string, flags: string | undefined): boolean {
  // Bound syntax validation and never match input text with the project's pattern.
  if (pattern.length > maxPatternLength) return false;
  try {
    void new RegExp(pattern, flags);
    return true;
  } catch {
    return false;
  }
}

function singleStatementValue(statement: Statement) {
  if (ts.isExpressionStatement(statement)) return statement.expression;
  if (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1)
    return statement.declarationList.declarations[0].initializer;
}

function immediatelyBreaksAfter(body: Statement, call: CallExpression): boolean {
  if (!ts.isBlock(body) || body.statements.length !== 2) return false;
  const [match, exit] = body.statements;
  if (!ts.isBreakStatement(exit) || exit.label) return false;
  const value = singleStatementValue(match);
  return value !== undefined && ts.skipOuterExpressions(value) === call;
}

function inRepeatedWork(node: NewExpression, call: CallExpression, checker: CheckerAdapter): boolean {
  const owner = findRepeatOwner(node, checker);
  if (!owner) return false;
  if (ts.isDoStatement(owner) || ts.isWhileStatement(owner)) {
    return (
      ts.skipOuterExpressions(owner.expression).kind !== ts.SyntaxKind.FalseKeyword &&
      !immediatelyBreaksAfter(owner.statement, call)
    );
  }
  return true;
}

function checkRebuiltRegExp(node: NewExpression, { checker, report }: PerformanceRuleContext): void {
  if (!isUnshadowedGlobal(ts.skipOuterExpressions(node.expression), 'RegExp', checker)) return;
  const argumentsList = node.arguments;
  if (!argumentsList || !argumentsList.length || argumentsList.length > 2) return;
  const pattern = ts.skipOuterExpressions(argumentsList[0]);
  const flags = argumentsList[1] && ts.skipOuterExpressions(argumentsList[1]);
  if (
    !ts.isStringLiteralLike(pattern) ||
    (flags && (!ts.isStringLiteralLike(flags) || !validStatelessFlags(flags.text)))
  )
    return;
  const value = outerExpression(node);
  const access = value.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== value || !matchMethods.has(access.name.text))
    return;
  const call = access.parent;
  if (
    !ts.isCallExpression(call) ||
    call.expression !== access ||
    ts.isOptionalChain(call) ||
    standardInterface(call, checker) !== 'RegExp' ||
    !inRepeatedWork(node, call, checker) ||
    !validPattern(pattern.text, flags?.text) ||
    rewritesRegExp(node.getSourceFile(), checker)
  )
    return;
  report(
    node,
    fixedRegExpRuleId,
    'Repeated work allocates a RegExp with the same pattern and flags each time.',
    'Measure the allocation cost in this loop before reusing the RegExp. Engines can cache compiled patterns.',
  );
}

export { checkRebuiltRegExp, fixedRegExpRuleId };
