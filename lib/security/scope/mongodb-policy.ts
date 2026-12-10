// `mongodb-scope-unverified`: a MongoDB driver call on a collection that `mongodbScopes` protects
// must pin the configured field to the trusted authorization helper. The collection is named by a
// literal `db.collection('invoices')`, directly or through a const. Needs resolved mongodb types.
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import { methodName, receiverOf, scopeMessage, resolvedDeclaration } from './object-filter.js';
import { mongoEvidence, mongoOperations } from './mongo-operations.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const { plain } = scopeEvidence();
const ruleId = 'mongodb-scope-unverified';
const packages = ['mongodb'];

function collectionName(receiver: Expression, checker: CheckerAdapter): string | undefined {
  let node = plain(receiver);
  if (ts.isIdentifier(node)) {
    const declaration = resolvedDeclaration(node, checker);
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
      !declaration.initializer
    )
      return;
    node = plain(declaration.initializer);
  }
  if (
    ts.isCallExpression(node) &&
    ts.isPropertyAccessExpression(node.expression) &&
    node.expression.name.text === 'collection' &&
    declaredInPackage(node.expression.name, checker, packages)
  )
    return stringValue(node.arguments[0]);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.mongodbScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call) || !mongoOperations.has(operation)) return;
  const access = call.expression;
  const site = ts.isPropertyAccessExpression(access) ? access.name : access;
  if (!declaredInPackage(site, context.checker, packages)) return;
  const collection = collectionName(receiver, context.checker);
  if (!collection || !Object.hasOwn(scopes, collection)) return;
  if (!context.strictNullChecks) {
    context.report(site, ruleId, scopeMessage(collection, 'Enable strictNullChecks to verify the scope value.'));
    return;
  }
  const evidence = mongoEvidence(operation, call.arguments, scopes[collection], context.checker, false);
  if (evidence) context.report(site, ruleId, scopeMessage(collection, evidence.detail), evidence.contextualReason);
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
