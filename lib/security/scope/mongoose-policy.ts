// `mongoose-scope-unverified`: a Mongoose model call on a model that `mongooseScopes` protects must
// pin the configured path to the trusted authorization helper. Needs resolved mongoose types.
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, decoratorCall, decoratorsOf, stringValue } from '../../performance/schema/ts-helpers.js';
import {
  chainedCalls,
  methodName,
  mongoSyntax,
  receiverOf,
  scopeMessage,
  resolvedDeclaration,
  scopedFilter,
} from './object-filter.js';
import { mongoEvidence, mongoOperations } from './mongo-operations.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain } = scopeEvidence();
const ruleId = 'mongoose-scope-unverified';
const packages = ['mongoose'];
const primaryKeyCalls = new Set(['findById', 'findByIdAndUpdate', 'findByIdAndDelete']);
// Query methods that add filter conditions after the model call.
const chainedConditions = new Set(['where', 'and', 'or', 'nor', 'merge', 'setQuery', 'find', 'findOne']);
const scopePreservingReads = new Set(['exec', 'lean', 'limit', 'populate', 'select', 'skip', 'sort']);

interface ModelTarget {
  name: string;
  compilation?: CallExpression;
}

function hookEvents(argument: Expression | undefined): string[] | undefined {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  const events = ts.isArrayLiteralExpression(value) ? value.elements.map(stringValue) : [stringValue(value)];
  if (events.every((event) => event !== undefined)) return events;
}

// Only top-level hooks registered before model compilation can prove scope for a direct read.
function hasScopeHook(
  compilation: CallExpression,
  operation: string,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): boolean {
  const schema = compilation.arguments[1] && plain(compilation.arguments[1]);
  const declaration = schema && ts.isIdentifier(schema) ? resolvedDeclaration(schema, checker) : undefined;
  const source = compilation.getSourceFile();
  const modelStatement = ts.findAncestor(compilation, ts.isVariableStatement);
  if (
    !schema ||
    !ts.isIdentifier(schema) ||
    !declaration ||
    declaration.getSourceFile() !== source ||
    modelStatement?.parent !== source
  )
    return false;
  const hooks: CallExpression[] = [];
  let opaque = false;
  const visit = (candidate: Node): void => {
    if (opaque) return;
    if (
      ts.isIdentifier(candidate) &&
      candidate.text === schema.text &&
      candidate !== schema &&
      candidate.parent !== declaration &&
      resolvedDeclaration(candidate, checker) === declaration
    ) {
      const access = candidate.parent;
      if (
        !ts.isPropertyAccessExpression(access) ||
        access.expression !== candidate ||
        !ts.isCallExpression(access.parent) ||
        access.parent.expression !== access
      ) {
        opaque = true;
        return;
      }
    }
    if (ts.isCallExpression(candidate)) {
      const receiver = receiverOf(candidate);
      if (receiver && ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === declaration) {
        const direct = ts.isExpressionStatement(candidate.parent) && candidate.parent.parent === source;
        if (direct && candidate.pos >= modelStatement.pos) return;
        const method = methodName(candidate);
        if (!declaredInPackage(candidate.expression, checker, packages)) {
          opaque = true;
        } else if (method === 'pre') {
          const events = hookEvents(candidate.arguments[0]);
          if (!events) opaque = true;
          if (events?.includes(operation)) {
            if (!direct || candidate.arguments.length !== 2) opaque = true;
            else hooks.push(candidate);
          }
        } else if (method !== 'index') {
          opaque = true;
        }
      }
    }
    ts.forEachChild(candidate, visit);
  };
  ts.forEachChild(source, visit);
  if (opaque || hooks.length !== 1) return false;
  const callback = plain(hooks[0].arguments[1]);
  if (!ts.isFunctionExpression(callback) || callback.asteriskToken || callback.body.statements.length !== 1)
    return false;
  const statement = callback.body.statements[0];
  if (!ts.isExpressionStatement(statement)) return false;
  const predicate = plain(statement.expression);
  return (
    ts.isCallExpression(predicate) &&
    methodName(predicate) === 'where' &&
    receiverOf(predicate)?.kind === ts.SyntaxKind.ThisKeyword &&
    predicate.arguments.length === 1 &&
    declaredInPackage(predicate.expression, checker, packages) &&
    scopedFilter(predicate.arguments[0], scope, checker, mongoSyntax(scope.field))
  );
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
  if (name) return { name, compilation: node };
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
    if (injected) return { name: injected };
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
  if (!model || !Object.hasOwn(scopes, model.name)) return;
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
  const chain = chainedCalls(call);
  const provenHook =
    model.compilation &&
    (operation === 'find' || operation === 'findOne') &&
    // The third argument is query options, which can disable middleware.
    call.arguments.length <= 2 &&
    chain.every(
      (step) =>
        scopePreservingReads.has(step.name) && declaredInPackage(step.call.expression, context.checker, packages),
    ) &&
    hasScopeHook(model.compilation, operation, scope, context.checker);
  const evidence = provenHook
    ? undefined
    : mongoEvidence(operation === 'exists' ? 'findOne' : operation, call.arguments, scope, context.checker, true);
  if (evidence) {
    // `Invoice.find().where({ organizationId })` adds its conditions after the call this check reads.
    const chainedFilter = chain.some((step) => chainedConditions.has(step.name));
    const contextualReason =
      evidence.contextualReason ??
      (chainedFilter ? 'Chained query conditions need a separate scope review.' : undefined);
    context.report(site, ruleId, scopeMessage(model.name, evidence.detail), contextualReason);
    return;
  }
  if (chain.some((step) => step.name === 'populate'))
    context.report(
      site,
      ruleId,
      scopeMessage(model.name, 'Populated documents come from other models. Verify their scope separately.'),
      'Populated paths need a separate scope review.',
    );
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
