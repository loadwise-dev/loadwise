// The browser-storage exemption of the swallowed-error rule: storage access throws in private mode or when it is
// blocked, and a page that cannot persist still works.
import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import { calleeNames, withoutWrappers } from './swallowed-error-helpers.js';
import type { Block, CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

function declaredNames(tryBlock: Block): Set<string> {
  const names = new Set<string>();
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name)) names.add(node.name.text);
  });
  return names;
}

// Browsers throw from storage access in private mode or when storage is blocked, and the page works
// without persistence.
const browserStorageNames = new Set(['localStorage', 'sessionStorage']);

function isBrowserStorage(expression: Expression, checker?: CheckerAdapter): boolean {
  const receiver = withoutWrappers(expression);
  if (ts.isPropertyAccessExpression(receiver) && ['window', 'globalThis'].includes(receiver.expression.getText())) {
    const host = receiver.expression;
    const isGlobalHost = !checker || (ts.isIdentifier(host) && isUnshadowedGlobal(host, host.text, checker));
    return isGlobalHost && browserStorageNames.has(receiver.name.text);
  }
  return (
    ts.isIdentifier(receiver) &&
    browserStorageNames.has(receiver.text) &&
    (!checker || isUnshadowedGlobal(receiver, receiver.text, checker))
  );
}

// What a swallow rule accepts without a finding. `{}` is proven; a `contextualReason` means the code looks like
// the accepted pattern but rests on a guess the author should confirm, so the finding stays, hidden by default.
export interface Exemption {
  contextualReason?: string;
}

const storageGlobalNames: ReadonlySet<string> = new Set(['window', 'globalThis', ...browserStorageNames]);
const STORAGE_SHADOW_REASON =
  'This file declares a binding named like a browser global, and without type information it cannot be told apart from the real storage; confirm the call reaches browser storage.';
const STORAGE_STATE_REASON =
  'The try block also changes state besides storage; confirm skipping that change when storage throws is acceptable.';
const STORAGE_CONVERSION_REASON =
  'The try block converts a value with String or JSON.stringify, which can throw for some values; confirm the value is always plain.';

function declaresAnyName(root: Node, names: ReadonlySet<string>): boolean {
  let found = false;
  walkNodes(root, (node: Node) => {
    const declares =
      (ts.isVariableDeclaration(node) ||
        ts.isParameter(node) ||
        ts.isBindingElement(node) ||
        ts.isFunctionDeclaration(node) ||
        ts.isClassDeclaration(node) ||
        ts.isImportSpecifier(node) ||
        ts.isImportClause(node) ||
        ts.isNamespaceImport(node)) &&
      node.name !== undefined &&
      ts.isIdentifier(node.name) &&
      names.has(node.name.text);
    if (declares) found = true;
    return found;
  });
  return found;
}

// Sees past the name only with a checker: a value of a primitive type converts without throwing.
function isPlainConversion(call: CallExpression, checker?: CheckerAdapter): boolean {
  const primitive =
    ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BooleanLike | ts.TypeFlags.Undefined;
  return (
    checker !== undefined &&
    call.arguments.length === 1 &&
    (checker.getTypeAtLocation(call.arguments[0]).flags & primitive) !== 0
  );
}

function changesOuterState(node: Node, locals: ReadonlySet<string>): boolean {
  const target = ts.isBinaryExpression(node)
    ? ts.isAssignmentOperator(node.operatorToken.kind) && node.left
    : (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      node.operand;
  if (!target) return ts.isDeleteExpression(node);
  return !(ts.isIdentifier(target) && locals.has(target.text));
}

function onlyTouchesBrowserStorage(tryBlock: Block, checker?: CheckerAdapter): Exemption | undefined {
  let storageCalls = 0;
  let otherWork = false;
  let contextualReason: string | undefined;
  const locals = declaredNames(tryBlock);
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isAwaitExpression(node) || ts.isNewExpression(node) || ts.isThrowStatement(node)) otherWork = true;
    if (changesOuterState(node, locals)) contextualReason ??= STORAGE_STATE_REASON;
    if (!ts.isCallExpression(node)) return;
    const callee = withoutWrappers(node.expression);
    if (ts.isPropertyAccessExpression(callee) && isBrowserStorage(callee.expression, checker)) storageCalls += 1;
    else if (!['String', 'JSON.stringify'].includes(calleeNames(node).join('.'))) otherWork = true;
    else if (!isPlainConversion(node, checker)) contextualReason ??= STORAGE_CONVERSION_REASON;
  });
  if (storageCalls === 0 || otherWork) return;
  if (!checker && declaresAnyName(tryBlock.getSourceFile(), storageGlobalNames))
    contextualReason ??= STORAGE_SHADOW_REASON;
  return { contextualReason };
}

export { declaredNames, declaresAnyName, onlyTouchesBrowserStorage };
