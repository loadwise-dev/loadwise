import { ts } from '../../shared/analysis/compiler.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const requestPayloadProperties = new Set(['body', 'query', 'params', 'files']);
const requestReceivers = /^(?:req|request|ctx\.request|context\.request|c\.req|event)$/;
const requestBodyReaders = new Set(['json', 'formData', 'text']);
const httpClientMethods = new Set(['get', 'post', 'put', 'patch', 'request']);
const httpClientNames = /^(?:axios|got|ky|httpService|http|client|apiClient)$/i;

// `const req = { body: [1, 2] }` is a local value, not request input, whatever its receiver is named.
function isLocalLiteral(receiver: Expression, checker: CheckerAdapter): boolean {
  let root = ts.skipOuterExpressions(receiver);
  while (ts.isPropertyAccessExpression(root)) root = ts.skipOuterExpressions(root.expression);
  if (!ts.isIdentifier(root)) return false;
  const declaration = checker.getSymbolAtLocation(root)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  return ts.isObjectLiteralExpression(initializer) || ts.isArrayLiteralExpression(initializer);
}

export function isRequestPayload(access: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(access) || !requestPayloadProperties.has(access.name.text)) return false;
  if (isLocalLiteral(access.expression, checker)) return false;
  return requestReceivers.test(access.expression.getText().replaceAll(/\s|\?/g, ''));
}

export function isRequestBodyRead(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = call.expression;
  return (
    ts.isPropertyAccessExpression(callee) &&
    requestBodyReaders.has(callee.name.text) &&
    !isLocalLiteral(callee.expression, checker) &&
    requestReceivers.test(callee.expression.getText().replaceAll(/\s|\?/g, ''))
  );
}

export function isHttpCall(call: CallExpression): boolean {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return callee.text === 'fetch' || callee.text === 'axios' || callee.text === 'got';
  if (!ts.isPropertyAccessExpression(callee) || !httpClientMethods.has(callee.name.text)) return false;
  const receiver = callee.expression;
  const receiverName = ts.isPropertyAccessExpression(receiver) ? receiver.name.text : receiver.getText();
  return httpClientNames.test(receiverName);
}
