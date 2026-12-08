// `mongoose-scope-unverified`: a Mongoose model call on a model that `mongooseScopes` protects must
// pin the configured path to the trusted authorization helper. A schema with query middleware or a
// plugin is trusted to add the scope. Needs resolved mongoose types.
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, decoratorCall, decoratorsOf, stringValue } from '../../performance/schema/ts-helpers.js';
import { chainedCalls, methodName, receiverOf, scopeMessage, resolvedDeclaration } from './object-filter.js';
import { mongoEvidence, mongoOperations } from './mongo-operations.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain } = scopeEvidence();
const ruleId = 'mongoose-scope-unverified';
const packages = ['mongoose'];
const primaryKeyCalls = new Set(['findById', 'findByIdAndUpdate', 'findByIdAndDelete']);
// Query methods that add filter conditions after the model call.
const chainedConditions = new Set(['where', 'and', 'or', 'nor', 'merge', 'setQuery', 'find', 'findOne']);

interface ModelTarget {
  name: string;
  // The schema registers query middleware or a plugin, which this check trusts to add the scope.
  scoped: boolean;
}

// `schema.pre(...)` or `schema.plugin(...)` anywhere in the schema's file.
function schemaHasMiddleware(schema: Expression | undefined, checker: CheckerAdapter): boolean {
  const node = schema && plain(schema);
  const declaration = node && ts.isIdentifier(node) ? resolvedDeclaration(node, checker) : undefined;
  if (!declaration) return false;
  let found = false;
  const visit = (candidate: Node): void => {
    if (found) return;
    if (
      ts.isCallExpression(candidate) &&
      ts.isPropertyAccessExpression(candidate.expression) &&
      ['pre', 'plugin'].includes(candidate.expression.name.text) &&
      ts.isIdentifier(candidate.expression.expression) &&
      resolvedDeclaration(candidate.expression.expression, checker) === declaration
    )
      found = true;
    else ts.forEachChild(candidate, visit);
  };
  visit(declaration.getSourceFile());
  return found;
}

// `model('Invoice', schema)` or `mongoose.model(...)`, also behind `models.Invoice ?? ...`.
function compiledModel(initializer: Expression | undefined, checker: CheckerAdapter): ModelTarget | undefined {
  let node = initializer && plain(initializer);
  while (node && ts.isBinaryExpression(node)) node = plain(node.right);
  if (!node || !ts.isCallExpression(node)) return;
  const callee = plain(node.expression);
  const named = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  if (!ts.isIdentifier(named) || named.text !== 'model' || !declaredInPackage(callee, checker, packages)) return;
  const name = stringValue(node.arguments[0]);
  if (name) return { name, scoped: schemaHasMiddleware(node.arguments[1], checker) };
}

// `@InjectModel(Invoice.name) private invoices: Model<Invoice>` in NestJS names the model by class.
function injectedModel(declaration: Node): string | undefined {
  for (const decorator of decoratorsOf(declaration)) {
    const call = decoratorCall(decorator);
    if (call?.name !== 'InjectModel') continue;
    const argument = call.args[0] && plain(call.args[0]);
    if (
      argument &&
      ts.isPropertyAccessExpression(argument) &&
      argument.name.text === 'name' &&
      ts.isIdentifier(argument.expression)
    )
      return argument.expression.text;
    return stringValue(argument);
  }
}

function modelTarget(receiver: Expression, checker: CheckerAdapter): ModelTarget | undefined {
  const node = plain(receiver);
  const name = ts.isPropertyAccessExpression(node) ? node.name : node;
  if (!ts.isIdentifier(name)) return;
  const declaration = resolvedDeclaration(name, checker);
  if (!declaration) return;
  if (ts.isVariableDeclaration(declaration)) return compiledModel(declaration.initializer, checker);
  if (ts.isParameter(declaration) || ts.isPropertyDeclaration(declaration)) {
    const injected = injectedModel(declaration);
    if (injected) return { name: injected, scoped: false };
  }
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.mongooseScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call)) return;
  if (!(mongoOperations.has(operation) || primaryKeyCalls.has(operation) || ['create', 'exists'].includes(operation)))
    return;
  const access = call.expression;
  const site = ts.isPropertyAccessExpression(access) ? access.name : access;
  if (!declaredInPackage(site, context.checker, packages)) return;
  const model = modelTarget(receiver, context.checker);
  if (!model || model.scoped || !Object.hasOwn(scopes, model.name)) return;
  const scope = scopes[model.name];
  if (!context.strictNullChecks) {
    context.report(site, ruleId, scopeMessage(model.name, 'Enable strictNullChecks to verify the scope value.'));
    return;
  }
  if (primaryKeyCalls.has(operation)) {
    context.report(
      site,
      ruleId,
      scopeMessage(model.name, 'An _id lookup does not prove the scope. Filter by _id and ' + scope.field + '.'),
    );
    return;
  }
  const evidence = mongoEvidence(
    operation === 'exists' ? 'findOne' : operation,
    call.arguments,
    scope,
    context.checker,
    true,
  );
  if (evidence) {
    // `Invoice.find().where({ organizationId })` adds its conditions after the call this check reads.
    const chainedFilter = chainedCalls(call).some((step) => chainedConditions.has(step.name));
    const contextualReason =
      evidence.contextualReason ??
      (chainedFilter ? 'Chained query conditions need a separate scope review.' : undefined);
    context.report(site, ruleId, scopeMessage(model.name, evidence.detail), contextualReason);
    return;
  }
  if (chainedCalls(call).some((step) => step.name === 'populate'))
    context.report(
      site,
      ruleId,
      scopeMessage(model.name, 'Populated documents come from other models. Verify their scope separately.'),
      'Populated paths need a separate scope review.',
    );
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
