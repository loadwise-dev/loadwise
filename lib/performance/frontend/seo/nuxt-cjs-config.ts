import { ts } from '../../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { Expression, ObjectLiteralExpression, SourceFile } from 'typescript';

// Mutation bookkeeping for a CommonJS `nuxt.config`: c12 evaluates the assignments in order, so a later write
// decides the effective value of the properties the object literal declared.

const mutatedCjsKeys = new WeakMap<ObjectLiteralExpression, Set<string>>();
// The final literal assigned to a top-level CommonJS export, so `module.exports.ssr = false` after the object
// literal still resolves to `false` instead of an unknown value.
const finalCjsLiterals = new WeakMap<ObjectLiteralExpression, Map<string, Expression>>();

function unwrapConfigExpression(expression: Expression | undefined): ObjectLiteralExpression | undefined {
  let value = unwrapExpression(expression);
  if (value && ts.isCallExpression(value)) {
    const callee = unwrapExpression(value.expression);
    if (!callee || !ts.isIdentifier(callee) || callee.text !== 'defineNuxtConfig') return undefined;
    value = unwrapExpression(value.arguments[0]);
  }
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function cjsRootMutationKey(
  left: Expression,
  exportsLinked: boolean,
): { target: 'module.exports' | 'exports' | 'exports.default'; key: string; depth: number } | undefined {
  const chain: Array<string | '*'> = [];
  let cursor: Expression | undefined = left;
  while (cursor) {
    if (ts.isPropertyAccessExpression(cursor)) {
      chain.unshift(cursor.name.text);
      cursor = unwrapExpression(cursor.expression);
      continue;
    }
    if (ts.isElementAccessExpression(cursor)) {
      const arg = unwrapExpression(cursor.argumentExpression);
      chain.unshift(arg && ts.isStringLiteralLike(arg) ? arg.text : '*');
      cursor = unwrapExpression(cursor.expression);
      continue;
    }
    break;
  }
  if (!cursor || !ts.isIdentifier(cursor) || chain.length < 1) return undefined;
  if (cursor.text === 'module' && chain[0] === 'exports') {
    if (chain.length < 2) return undefined;
    return { target: 'module.exports', key: chain[1], depth: chain.length - 2 };
  }
  if (exportsLinked && cursor.text === 'exports') {
    if (chain[0] === 'default') {
      if (chain.length < 2) return undefined;
      return { target: 'exports.default', key: chain[1], depth: chain.length - 2 };
    }
    return { target: 'exports', key: chain[0], depth: chain.length - 1 };
  }
  return undefined;
}

function recordsExportMutation(mutation: { target: string }, fromExportsDefault: boolean): boolean {
  return fromExportsDefault
    ? mutation.target === 'exports.default'
    : mutation.target === 'module.exports' || mutation.target === 'exports';
}

// A literal that c12 assigns as-is, so a later write replaces the property with a known value.
function assignedLiteral(expression: Expression | undefined): Expression | undefined {
  const value = unwrapExpression(expression);
  if (!value) return undefined;
  if (ts.isStringLiteralLike(value) || ts.isNumericLiteral(value)) return value;
  if (
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  )
    return value;
  return undefined;
}

// A later write replaces the property value, so only the newest depth-0 literal can still be resolved.
function recordRootMutation(
  mutation: { key: string; depth: number },
  right: Expression | undefined,
  mutated: Set<string>,
  finalLiterals: Map<string, Expression>,
): void {
  mutated.add(mutation.key);
  if (mutation.key === '*') {
    finalLiterals.clear();
    return;
  }
  const literal = mutation.depth === 0 ? assignedLiteral(right) : undefined;
  if (literal) finalLiterals.set(mutation.key, literal);
  else finalLiterals.delete(mutation.key);
}

function staticMemberName(expression: Expression): { receiver: Expression; name: string } | undefined {
  if (ts.isPropertyAccessExpression(expression)) {
    return { receiver: expression.expression, name: expression.name.text };
  }
  if (ts.isElementAccessExpression(expression)) {
    const arg = unwrapExpression(expression.argumentExpression);
    if (arg && ts.isStringLiteralLike(arg)) return { receiver: expression.expression, name: arg.text };
  }
  return undefined;
}

function isObjectAssignCall(expression: Expression): { target: Expression } | undefined {
  if (!ts.isCallExpression(expression)) return undefined;
  const callee = unwrapExpression(expression.expression);
  if (!callee || !ts.isPropertyAccessExpression(callee) || callee.name.text !== 'assign') return undefined;
  const owner = unwrapExpression(callee.expression);
  if (!owner || !ts.isIdentifier(owner) || owner.text !== 'Object') return undefined;
  const target = unwrapExpression(expression.arguments[0]);
  return target ? { target } : undefined;
}

function isExportTarget(
  target: Expression,
  effectiveFromExportsDefault: boolean,
  exportsLinkedToModuleExports: boolean,
): boolean {
  const member = staticMemberName(target);
  if (member) {
    const owner = unwrapExpression(member.receiver);
    if (!owner || !ts.isIdentifier(owner)) return false;
    if (owner.text === 'module' && member.name === 'exports') return !effectiveFromExportsDefault;
    if (exportsLinkedToModuleExports && owner.text === 'exports' && member.name === 'default') {
      return effectiveFromExportsDefault;
    }
    return false;
  }
  return (
    !effectiveFromExportsDefault && exportsLinkedToModuleExports && ts.isIdentifier(target) && target.text === 'exports'
  );
}

interface CjsScanState {
  effective: ObjectLiteralExpression | undefined;
  effectiveFromExportsDefault: boolean;
  exportsLinkedToModuleExports: boolean;
  mutated: Set<string>;
  finalLiterals: Map<string, Expression>;
}

function resetEffectiveExport(
  state: CjsScanState,
  expression: Expression,
  fromExportsDefault: boolean,
  keepLinked: boolean,
): void {
  state.effective = unwrapConfigExpression(expression);
  state.effectiveFromExportsDefault = fromExportsDefault;
  state.exportsLinkedToModuleExports = keepLinked;
  state.mutated = new Set();
  state.finalLiterals = new Map();
}

function exportReplacementKind(left: Expression): 'module.exports' | 'exports.default' | undefined {
  const member = staticMemberName(left);
  const owner = member && unwrapExpression(member.receiver);
  if (!member || !owner || !ts.isIdentifier(owner)) return undefined;
  if (owner.text === 'module' && member.name === 'exports') return 'module.exports';
  if (owner.text === 'exports' && member.name === 'default') return 'exports.default';
  return undefined;
}

function processCjsExpressionStatement(expr: Expression, state: CjsScanState): void {
  const assign = isObjectAssignCall(expr);
  if (
    assign &&
    state.effective &&
    isExportTarget(assign.target, state.effectiveFromExportsDefault, state.exportsLinkedToModuleExports)
  ) {
    state.mutated.add('*');
    state.finalLiterals.clear();
    return;
  }
  if (!ts.isBinaryExpression(expr)) return;
  const op = expr.operatorToken.kind;
  if (op < ts.SyntaxKind.FirstAssignment || op > ts.SyntaxKind.LastAssignment) return;
  const left = unwrapExpression(expr.left);
  if (!left) return;
  if (op === ts.SyntaxKind.EqualsToken) {
    const replacement = exportReplacementKind(left);
    if (replacement === 'module.exports') {
      resetEffectiveExport(state, expr.right, false, false);
      return;
    }
    if (replacement === 'exports.default' && state.exportsLinkedToModuleExports) {
      resetEffectiveExport(state, expr.right, true, state.exportsLinkedToModuleExports);
      return;
    }
  }
  if (!state.effective) return;
  const mutation = cjsRootMutationKey(left, state.exportsLinkedToModuleExports);
  if (mutation && recordsExportMutation(mutation, state.effectiveFromExportsDefault)) {
    recordRootMutation(
      mutation,
      op === ts.SyntaxKind.EqualsToken ? expr.right : undefined,
      state.mutated,
      state.finalLiterals,
    );
  }
}

function commonJsConfigObject(sourceFile: SourceFile): ObjectLiteralExpression | undefined {
  const state: CjsScanState = {
    effective: undefined,
    effectiveFromExportsDefault: false,
    exportsLinkedToModuleExports: true,
    mutated: new Set(),
    finalLiterals: new Map(),
  };
  for (const statement of sourceFile.statements) {
    if (ts.isExportAssignment(statement) && statement.isExportEquals) {
      resetEffectiveExport(state, statement.expression, false, false);
      continue;
    }
    if (!ts.isExpressionStatement(statement)) continue;
    const expr = unwrapExpression(statement.expression);
    if (expr) processCjsExpressionStatement(expr, state);
  }
  if (state.effective && state.mutated.size > 0) mutatedCjsKeys.set(state.effective, state.mutated);
  if (state.effective && state.finalLiterals.size > 0) finalCjsLiterals.set(state.effective, state.finalLiterals);
  return state.effective;
}

export { commonJsConfigObject, finalCjsLiterals, mutatedCjsKeys, unwrapConfigExpression };
