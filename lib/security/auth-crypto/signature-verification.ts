import { ts } from '../../shared/analysis/compiler.js';
import { fileMentions } from './shared.js';
import {
  resolveImportedBinding,
  resolveRequiredModule,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const synchronousVerifyArgumentCount = 4;

function isNodeCryptoVerify(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee)) {
    const binding = resolveImportedBinding(callee, checker, { includeDefaultMembers: true });
    return binding?.module === 'crypto' && binding.exported === 'verify';
  }
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'verify') return false;
  const receiver = unwrapExpression(callee.expression);
  const binding = resolveImportedBinding(receiver, checker) ?? resolveRequiredModule(receiver, checker);
  return binding?.module === 'crypto' && (binding.exported === '*' || binding.exported === 'default');
}

function checkDiscardedSignatureVerification(call: CallExpression, context: SecurityRuleContext) {
  if (
    call.arguments.length !== synchronousVerifyArgumentCount ||
    call.arguments.some(ts.isSpreadElement) ||
    !fileMentions(context.sourceFile, ['crypto'])
  )
    return;
  let expression: Node = call;
  while (ts.isOuterExpression(expression.parent)) expression = expression.parent;
  if (!ts.isExpressionStatement(expression.parent) || !isNodeCryptoVerify(call, context.checker)) return;
  context.report(
    call,
    'discarded-signature-verification-result',
    'The synchronous Node.js crypto.verify() result is ignored. Check the boolean or return it before trusting the signed data.',
  );
}

export { checkDiscardedSignatureVerification };
