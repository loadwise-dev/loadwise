import { ts } from '../shared/analysis/compiler.js';
import type { Identifier } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// `const has = require('lodash').has` binds one export of the required module.
export function requiredMemberBinding(identifier: Identifier, checker: CheckerAdapter) {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const member = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isPropertyAccessExpression(member)) return;
  const required = ts.skipOuterExpressions(member.expression);
  if (!ts.isCallExpression(required) || !ts.isIdentifier(required.expression)) return;
  const [moduleArgument] = required.arguments;
  if (required.expression.text !== 'require' || required.arguments.length !== 1) return;
  if (!ts.isStringLiteralLike(moduleArgument)) return;
  return { module: moduleArgument.text, exported: member.name.text };
}
