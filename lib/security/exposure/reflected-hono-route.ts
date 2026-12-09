// Recognize same-file named handlers only for the reflected response rule.
import { ts } from '../../performance/engine/compiler.js';
import {
  constInitializer,
  importedMember,
  outermostExpression,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../auth-crypto/shared.js';
import { honoContext } from '../taint/sources.js';
import type { Expression, Identifier, SignatureDeclaration } from 'typescript';
import type { CheckerAdapter, TaintParameterModel } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const routeMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'options', 'head', 'all', 'on', 'use']);

function handlerName(handler: SignatureDeclaration): Identifier | undefined {
  if (ts.isFunctionDeclaration(handler)) return handler.name;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
  const declaration = outermostExpression(handler).parent;
  if (
    ts.isVariableDeclaration(declaration) &&
    hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) &&
    ts.isIdentifier(declaration.name)
  )
    return declaration.name;
}

function isHonoRouteRegistration(reference: Identifier, checker: CheckerAdapter): boolean {
  const argument = outermostExpression(reference);
  const registration = argument.parent;
  if (!ts.isCallExpression(registration)) return false;
  const callee = unwrapExpression(registration.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  if (!method || !routeMethods.has(method)) return false;
  const index = registration.arguments.indexOf(argument);
  if (index < 0) return false;
  if (method !== 'use') {
    const pathIndex = method === 'on' ? 1 : 0;
    const path = unwrapExpression(registration.arguments[pathIndex]);
    if (index <= pathIndex || !path || !ts.isStringLiteralLike(path) || !/^[/*]/.test(path.text)) return false;
  }

  const app = unwrapExpression(callee.expression);
  if (!ts.isIdentifier(app)) return false;
  const creation = constInitializer(app, checker);
  if (!creation || !ts.isNewExpression(creation)) return false;
  const constructor = importedMember(creation.expression, checker);
  return constructor?.module === 'hono' && constructor.exported === 'Hono';
}

function namedHonoParameterModel(receiver: Expression, checker: CheckerAdapter): TaintParameterModel | undefined {
  const value = unwrapExpression(receiver);
  if (!ts.isIdentifier(value)) return;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || declaration.parent.parameters[0] !== declaration) return;
  const name = handlerName(declaration.parent);
  if (!name) return;
  const references = referencesOf(name, name.getSourceFile(), checker);
  if (references.some((use) => ts.isAssignmentTarget(use))) return;
  if (references.some((use) => isHonoRouteRegistration(use, checker))) return { declaration, container: honoContext };
}

export { namedHonoParameterModel };
