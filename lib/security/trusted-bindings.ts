import { ts } from '../shared/analysis/compiler.js';
import { stripExpression } from './bindings.js';
import type { Expression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';
import type { TrustedBindingUse, TrustedSecurityBinding } from '../shared/types/settings.js';

function importOf(expression: Expression, context: SecurityRuleContext) {
  const value = stripExpression(expression);
  const receiver = ts.isPropertyAccessExpression(value) ? value.expression : value;
  if (!ts.isIdentifier(receiver) || ts.isOptionalChain(value)) return;
  const declarations = context.checker.getSymbolAtLocation(receiver)?.declarations;
  if (declarations?.length !== 1) return;
  const [declaration] = declarations;
  let exported: string;
  let clause;
  if (ts.isNamespaceImport(declaration) && ts.isPropertyAccessExpression(value)) {
    exported = value.name.text;
    clause = declaration.parent;
  } else if (ts.isImportSpecifier(declaration) && ts.isIdentifier(value) && !declaration.isTypeOnly) {
    exported = (declaration.propertyName ?? declaration.name).text;
    clause = declaration.parent.parent;
  } else if (ts.isImportClause(declaration) && ts.isIdentifier(value)) {
    exported = 'default';
    clause = declaration;
  } else return;

  const { parent } = clause;
  if (clause.isTypeOnly || !ts.isImportDeclaration(parent) || !ts.isStringLiteral(parent.moduleSpecifier)) return;
  return { module: parent.moduleSpecifier.text, exported };
}

export function trustedBindingAt(expression: Expression, use: TrustedBindingUse, context: SecurityRuleContext) {
  const bindings = context.policy?.security?.trustedBindings;
  if (!bindings?.length) return;
  const identity = importOf(expression, context);
  if (!identity) return;
  return bindings.find(
    (binding) => binding.use === use && binding.module === identity.module && binding.export === identity.exported,
  );
}

export function withBindingGuidance(message: string, binding: TrustedSecurityBinding | undefined, guidance: string) {
  return binding ? `${message} Configured binding ${binding.module}#${binding.export} ${guidance}` : message;
}
