import { ts } from '../shared/analysis/compiler.js';
import { stripExpression } from './bindings.js';
import { calledExport, createdBy } from './injection/shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

const expressFactories = new Set(['*', 'default', 'Router']);

function expressRouterFactory(receiver: Expression, context: SecurityRuleContext): CallExpression | undefined {
  let found: CallExpression | undefined;
  createdBy(
    receiver,
    (factory) => {
      if (!ts.isCallExpression(factory)) return false;
      const binding = context.libraryCall(factory);
      if (binding?.module !== 'express' || !expressFactories.has(calledExport(binding) ?? '')) return false;
      found = factory;
      return true;
    },
    context.checker,
  );
  return found;
}

function isExpressRegistration(call: CallExpression, context: SecurityRuleContext): boolean {
  const callee = stripExpression(call.expression);
  return ts.isPropertyAccessExpression(callee) && Boolean(expressRouterFactory(callee.expression, context));
}

const responseChain = new Set(['status', 'type', 'set', 'header']);

function isHttpResponse(expression: Expression, context: SecurityRuleContext): boolean {
  let receiver = stripExpression(expression);
  while (
    ts.isCallExpression(receiver) &&
    ts.isPropertyAccessExpression(receiver.expression) &&
    responseChain.has(receiver.expression.name.text)
  ) {
    receiver = stripExpression(receiver.expression.expression);
  }
  if (context.isPackageType(receiver, ['express', 'fastify'], ['Response', 'FastifyReply'])) return true;
  if (!ts.isIdentifier(receiver)) return false;
  const parameter = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter)) return false;
  const handler = parameter.parent;
  if (!(ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) || handler.parameters[1] !== parameter)
    return false;
  const registration = handler.parent;
  return (
    ts.isCallExpression(registration) &&
    registration.arguments.includes(handler) &&
    isExpressRegistration(registration, context)
  );
}

export { expressRouterFactory, isExpressRegistration, isHttpResponse };
