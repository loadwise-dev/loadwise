// `mongoose-scope-unverified`: a Mongoose model call on a model that `mongooseScopes` protects must
// pin the configured path to the trusted authorization helper. Needs resolved mongoose types.
import { ts } from '../../performance/engine/compiler.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  outermostExpression,
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import {
  declaredInPackage,
  decoratorCall,
  decoratorsOf,
  packageOf,
  stringValue,
} from '../../performance/schema/ts-helpers.js';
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
import type { CallExpression, Expression, FunctionDeclaration, FunctionExpression, Node, Statement } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const ruleId = 'mongoose-scope-unverified';
const packages = ['mongoose'];
const pathOperators = new Set([
  'in',
  'nin',
  'ne',
  'gt',
  'gte',
  'lt',
  'lte',
  'exists',
  'regex',
  'all',
  'elemMatch',
  'mod',
  'size',
  'type',
]);
const primaryKeyCalls = new Set(['findById', 'findByIdAndUpdate', 'findByIdAndDelete']);
// Query methods that add filter conditions after the model call.
const chainedConditions = new Set(['where', 'and', 'or', 'nor', 'merge', 'setQuery', 'find', 'findOne', 'equals']);
const scopePreservingReads = new Set([
  'exec',
  'lean',
  'limit',
  'maxTimeMS',
  'populate',
  'select',
  'session',
  'skip',
  'sort',
  'then',
]);

interface ModelTarget {
  name: string;
  compilation?: CallExpression;
}

const globalPluginEvidence = new WeakMap<ProgramAdapter, boolean>();

type Assignments = ReadonlyMap<Node, readonly Expression[]>;

function pluginReceiver(
  receiver: Expression,
  checker: CheckerAdapter,
  assignments: Assignments,
  seen = new Set<Node>(),
): boolean {
  const expression = plain(receiver);
  const binding = resolveImportedBinding(expression, checker) ?? resolveRequiredModule(expression, checker);
  if (
    (binding?.module === 'mongoose' && ['*', 'default', 'mongoose', 'connection'].includes(binding.exported ?? '')) ||
    typeFromPackage(checker.getTypeAtLocation(expression), packages, ['Connection', 'Mongoose'])
  )
    return true;
  if (!ts.isIdentifier(expression)) return false;
  const declaration = resolvedDeclaration(expression, checker);
  if (!declaration || (!ts.isVariableDeclaration(declaration) && !ts.isParameter(declaration)) || seen.has(declaration))
    return false;
  seen.add(declaration);
  if (declaration.initializer && pluginReceiver(declaration.initializer, checker, assignments, seen)) return true;
  return assignments.get(declaration)?.some((value) => pluginReceiver(value, checker, assignments, seen)) ?? false;
}

function pluginTarget(target: Expression, checker: CheckerAdapter, assignments: Assignments): boolean {
  const binding = resolveImportedBinding(target, checker);
  if (binding?.module === 'mongoose' && binding.exported === 'plugin') return true;
  if (ts.isPropertyAccessExpression(target))
    return target.name.text === 'plugin' && pluginReceiver(target.expression, checker, assignments);
  if (ts.isElementAccessExpression(target) && pluginReceiver(target.expression, checker, assignments)) {
    const key = plain(target.argumentExpression);
    const method =
      staticMemberName(target) ?? (ts.isIdentifier(key) ? stringValue(constInitializer(key, checker)) : undefined);
    return method === undefined || method === 'plugin';
  }
  return false;
}

function pluginAlias(target: Expression, checker: CheckerAdapter, assignments: Assignments, seen: Set<Node>): boolean {
  const callee = plain(target);
  if (pluginTarget(callee, checker, assignments)) return true;
  if (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) {
    const method = staticMemberName(callee);
    return (method === 'call' || method === 'apply') && pluginAlias(callee.expression, checker, assignments, seen);
  }
  if (ts.isCallExpression(callee)) {
    const bound = plain(callee.expression);
    return (
      (ts.isPropertyAccessExpression(bound) || ts.isElementAccessExpression(bound)) &&
      staticMemberName(bound) === 'bind' &&
      pluginAlias(bound.expression, checker, assignments, seen)
    );
  }
  if (!ts.isIdentifier(callee)) return false;
  const declaration = resolvedDeclaration(callee, checker);
  if (!declaration || seen.has(declaration)) return false;
  seen.add(declaration);
  if (ts.isVariableDeclaration(declaration) || ts.isParameter(declaration)) {
    const values = assignments.get(declaration) ?? [];
    if (declaration.initializer && pluginAlias(declaration.initializer, checker, assignments, seen)) return true;
    return values.some((value) => pluginAlias(value, checker, assignments, seen));
  }
  if (!ts.isBindingElement(declaration) || !ts.isObjectBindingPattern(declaration.parent)) return false;
  const variable = declaration.parent.parent;
  const name = declaration.propertyName
    ? staticPropertyName(declaration.propertyName)
    : ts.isIdentifier(declaration.name)
      ? declaration.name.text
      : undefined;
  return (
    name === 'plugin' &&
    ts.isVariableDeclaration(variable) &&
    !!variable.initializer &&
    pluginReceiver(variable.initializer, checker, assignments)
  );
}

function hasGlobalPlugin(context: SecurityRuleContext): boolean {
  const { checker, program } = context;
  const cached = globalPluginEvidence.get(program);
  if (cached !== undefined) return cached;
  const sources = (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(
    (source) => !source.isDeclarationFile,
  );
  const assignments = new Map<Node, Expression[]>();
  const collect = (node: Node): void => {
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(node.left)
    ) {
      const declaration = resolvedDeclaration(node.left, checker);
      if (declaration && ts.isVariableDeclaration(declaration)) {
        const values = assignments.get(declaration);
        if (values) values.push(node.right);
        else assignments.set(declaration, [node.right]);
      }
    }
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
      const declaration = resolvedDeclaration(node.expression, checker);
      const initializer = constInitializer(node.expression, checker);
      const wrapper = declaration && ts.isFunctionDeclaration(declaration) ? declaration : initializer;
      if (
        wrapper &&
        (ts.isFunctionDeclaration(wrapper) || ts.isFunctionExpression(wrapper) || ts.isArrowFunction(wrapper))
      ) {
        for (const [index, parameter] of wrapper.parameters.entries()) {
          const argument = node.arguments[index];
          if (!argument || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) continue;
          const values = assignments.get(parameter);
          if (values) values.push(argument);
          else assignments.set(parameter, [argument]);
        }
      }
    }
    ts.forEachChild(node, collect);
  };
  for (const source of sources) collect(source);
  const visit = (node: Node): true | undefined => {
    if (ts.isCallExpression(node) && pluginAlias(node.expression, checker, assignments, new Set())) return true;
    return ts.forEachChild(node, visit);
  };
  const hasPlugin = sources.some(visit);
  globalPluginEvidence.set(program, hasPlugin);
  return hasPlugin;
}

function hookEvents(argument: Expression | undefined): string[] | undefined {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  const events = ts.isArrayLiteralExpression(value) ? value.elements.map(stringValue) : [stringValue(value)];
  if (events.every((event) => event !== undefined)) return events;
}

function addsUnrelatedScalarPaths(call: CallExpression, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  const paths = call.arguments[0] && plain(call.arguments[0]);
  if (call.arguments.length !== 1 || !paths || !ts.isObjectLiteralExpression(paths)) return false;
  return paths.properties.every((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const path = staticPropertyName(property.name);
    if (!path || !/^[a-zA-Z_][a-zA-Z0-9_]*$/.test(path) || path === scope.field || scope.field.startsWith(path + '.'))
      return false;
    if (['__proto__', 'constructor', 'prototype'].includes(path)) return false;
    const definition = plain(property.initializer);
    const type =
      ts.isObjectLiteralExpression(definition) && definition.properties.length === 1
        ? effectiveProperty(definition, 'type')
        : undefined;
    const constructor =
      type && type !== 'unknown' && ts.isPropertyAssignment(type) ? plain(type.initializer) : definition;
    return ['String', 'Number', 'Boolean', 'Date'].some((type) => isUnshadowedGlobal(constructor, type, checker));
  });
}

type HookEvidence = 'trusted' | 'replaced' | undefined;
const modelHookEvidence = new WeakMap<ProgramAdapter, WeakMap<CallExpression, Map<string, HookEvidence>>>();

function cachedScopeHook(
  compilation: CallExpression,
  operation: string,
  scope: ScopePolicy,
  context: SecurityRuleContext,
): HookEvidence {
  const program = modelHookEvidence.get(context.program) ?? new WeakMap<CallExpression, Map<string, HookEvidence>>();
  modelHookEvidence.set(context.program, program);
  const model = program.get(compilation) ?? new Map<string, HookEvidence>();
  program.set(compilation, model);
  const key = JSON.stringify([operation, scope]);
  if (!model.has(key)) model.set(key, scopeHookEvidence(compilation, operation, scope, context.checker));
  return model.get(key);
}

// Only unconditional hooks in the same statement block and registered before compilation can prove scope.
function scopeHookEvidence(
  compilation: CallExpression,
  operation: string,
  scope: ScopePolicy,
  checker: CheckerAdapter,
): HookEvidence {
  const schema = compilation.arguments[1] && plain(compilation.arguments[1]);
  const declaration = schema && ts.isIdentifier(schema) ? resolvedDeclaration(schema, checker) : undefined;
  const source = compilation.getSourceFile();
  const modelStatement = ts.findAncestor(compilation, ts.isVariableStatement);
  const block = modelStatement?.parent;
  if (
    !schema ||
    !ts.isIdentifier(schema) ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.getSourceFile() !== source ||
    !modelStatement ||
    !(modelStatement.declarationList.flags & ts.NodeFlags.Const) ||
    !block ||
    (!ts.isSourceFile(block) && !ts.isBlock(block)) ||
    ts.findAncestor(declaration, ts.isVariableStatement)?.parent !== block
  )
    return;
  const hooks: { callback: Expression; directProof: boolean }[] = [];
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
        const direct = ts.isExpressionStatement(candidate.parent) && candidate.parent.parent === block;
        if (direct && candidate.pos >= modelStatement.pos) return;
        const method = methodName(candidate);
        if (!declaredInPackage(candidate.expression, checker, packages)) {
          opaque = true;
        } else if (method === 'pre') {
          const events = hookEvents(candidate.arguments[0]);
          if (!events) opaque = true;
          if (events?.includes(operation)) {
            const [, optionsOrCallback, specifiedCallback] = candidate.arguments;
            let explicitOptions = false;
            if (specifiedCallback && optionsOrCallback) {
              const options = plain(optionsOrCallback);
              explicitOptions =
                ts.isObjectLiteralExpression(options) &&
                options.properties.every(
                  (property) =>
                    ts.isPropertyAssignment(property) &&
                    ['query', 'document'].includes(staticPropertyName(property.name) ?? '') &&
                    (plain(property.initializer).kind === ts.SyntaxKind.TrueKeyword ||
                      plain(property.initializer).kind === ts.SyntaxKind.FalseKeyword),
                );
              const query = ts.isObjectLiteralExpression(options) ? effectiveProperty(options, 'query') : undefined;
              if (
                query &&
                query !== 'unknown' &&
                ts.isPropertyAssignment(query) &&
                plain(query.initializer).kind === ts.SyntaxKind.FalseKeyword
              )
                return;
            }
            const callback = specifiedCallback ?? optionsOrCallback;
            if (!direct || ts.isOptionalChain(candidate) || !callback || candidate.arguments.length > 3) opaque = true;
            else hooks.push({ callback, directProof: !specifiedCallback || explicitOptions });
          }
        } else if (method !== 'index' && !(method === 'add' && addsUnrelatedScalarPaths(candidate, scope, checker))) {
          opaque = true;
        }
      }
    }
    ts.forEachChild(candidate, visit);
  };
  ts.forEachChild(source, visit);
  const callbackOf = (value: Expression): FunctionExpression | FunctionDeclaration | undefined => {
    const expression = plain(value);
    const declaration = ts.isIdentifier(expression) ? resolvedDeclaration(expression, checker) : undefined;
    if (declaration && ts.isFunctionDeclaration(declaration) && declaration.getSourceFile() === source)
      return declaration;
    const callback = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
    if (callback && ts.isFunctionExpression(callback) && callback.getSourceFile() === source) return callback;
  };
  const replacesFilter = (body: Node, incoming: ReadonlySet<Node>, visited: Set<Node>): boolean => {
    if (visited.has(body)) return false;
    visited.add(body);
    const isQuery = (value: Expression | undefined): boolean => {
      if (!value) return false;
      const receiver = plain(value);
      if (receiver.kind === ts.SyntaxKind.ThisKeyword) return true;
      if (!ts.isIdentifier(receiver)) return false;
      const declaration = resolvedDeclaration(receiver, checker);
      if (declaration && incoming.has(declaration)) return true;
      const initializer = constInitializer(receiver, checker);
      return initializer?.kind === ts.SyntaxKind.ThisKeyword;
    };
    const visit = (node: Node): true | undefined => {
      if (ts.isFunctionLike(node)) return;
      if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
        const target = plain(node.left);
        if (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) {
          const filter = plain(target.expression);
          const name = staticMemberName(target);
          if (
            (name === undefined || name === scope.field) &&
            ts.isCallExpression(filter) &&
            methodName(filter) === 'getFilter' &&
            isQuery(receiverOf(filter)) &&
            declaredQueryMethod(filter, checker) &&
            !trustedValue(node.right, scope, checker)
          )
            return true;
        }
      }
      if (ts.isCallExpression(node)) {
        if (isQuery(receiverOf(node)) && declaredQueryMethod(node, checker)) {
          const name = methodName(node);
          if (name === 'setQuery' && !scopedFilter(node.arguments[0], scope, checker, mongoSyntax(scope.field)))
            return true;
          if (name && scopeChange({ name, call: node }, undefined, undefined, scope, checker) === 'unscoped')
            return true;
        } else if (ts.isIdentifier(node.expression)) {
          const helper = callbackOf(node.expression);
          if (helper?.body) {
            const parameters = new Set<Node>(helper.parameters.filter((_, index) => isQuery(node.arguments[index])));
            if (parameters.size && replacesFilter(helper.body, parameters, visited)) return true;
          }
        }
      }
      return ts.forEachChild(node, visit);
    };
    const found = !!visit(body);
    visited.delete(body);
    return found;
  };
  for (const hook of hooks) {
    const callback = callbackOf(hook.callback);
    if (callback?.body && replacesFilter(callback.body, new Set(), new Set())) return 'replaced';
  }
  if (opaque || hooks.length !== 1) return;
  if (!hooks[0].directProof) return;
  const callback = callbackOf(hooks[0].callback);
  if (!callback?.body || callback.asteriskToken || callback.body.statements.length !== 1) return;
  const statement = callback.body.statements[0];
  if (!ts.isExpressionStatement(statement)) return;
  const predicate = plain(statement.expression);
  const trusted =
    ts.isCallExpression(predicate) &&
    methodName(predicate) === 'where' &&
    receiverOf(predicate)?.kind === ts.SyntaxKind.ThisKeyword &&
    predicate.arguments.length === 1 &&
    declaredInPackage(predicate.expression, checker, packages) &&
    scopedFilter(predicate.arguments[0], scope, checker, mongoSyntax(scope.field));
  return trusted ? 'trusted' : undefined;
}

// `model('Invoice', schema)` or `mongoose.model(...)`, also behind `models.Invoice ?? ...`.
function compiledModel(initializer: Expression | undefined, checker: CheckerAdapter): ModelTarget | undefined {
  const directCompilation = initializer && plain(initializer);
  let node = directCompilation;
  while (node && ts.isBinaryExpression(node)) node = plain(node.right);
  if (!node || !ts.isCallExpression(node)) return;
  const callee = plain(node.expression);
  const named = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  if (!ts.isIdentifier(named) || named.text !== 'model' || !declaredInPackage(callee, checker, packages)) return;
  const name = stringValue(node.arguments[0]);
  if (name) return { name, compilation: node === directCompilation ? node : undefined };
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
  if (ts.isCallExpression(node)) return compiledModel(node, checker);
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

function declaredQueryMethod(call: CallExpression, checker: CheckerAdapter): boolean {
  const member = call.expression;
  if (!ts.isElementAccessExpression(member)) return declaredInPackage(member, checker, packages);
  const name = methodName(call);
  return (
    !!name &&
    checker
      .getTypeAtLocation(member.expression)
      .getProperty(name)
      ?.declarations?.some((declaration) => packages.includes(packageOf(declaration) ?? '')) === true
  );
}

type QueryStep = ReturnType<typeof chainedCalls>[number];

function asyncReturn(statement: Node): boolean {
  const owner = ts.findAncestor(statement, ts.isFunctionLike);
  return (
    !!owner &&
    ts.canHaveModifiers(owner) &&
    ts.getModifiers(owner)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) === true
  );
}

interface StoredQueryTrace {
  steps: QueryStep[];
  opaque: boolean;
  execution?: Statement;
}

// Inspect direct query uses in this block. An escape leaves the effective filter uncertain.
function storedQuerySteps(end: Expression, checker: CheckerAdapter): StoredQueryTrace {
  const use = end.parent;
  const assigned =
    ts.isBinaryExpression(use) &&
    use.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    use.right === end &&
    ts.isIdentifier(use.left);
  const declaration = assigned ? resolvedDeclaration(use.left, checker) : use;
  const empty = { steps: [], opaque: false };
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return empty;
  const declarationStatement = declaration.parent.parent;
  const statement = assigned ? use.parent : declarationStatement;
  const block = statement.parent;
  if (
    (!ts.isVariableStatement(statement) && !ts.isExpressionStatement(statement)) ||
    (!ts.isBlock(block) && !ts.isSourceFile(block)) ||
    declarationStatement.parent !== block
  )
    return { steps: [], opaque: true };
  const changes: QueryStep[] = [];
  const refersToQuery = (node: Node): true | undefined => {
    if (ts.isIdentifier(node) && resolvedDeclaration(node, checker) === declaration) return true;
    return ts.forEachChild(node, refersToQuery);
  };
  if (
    !assigned &&
    ts.isVariableDeclarationList(declaration.parent) &&
    declaration.parent.declarations.slice(declaration.parent.declarations.indexOf(declaration) + 1).some(refersToQuery)
  )
    return { steps: changes, opaque: true };
  for (const next of block.statements.slice(block.statements.indexOf(statement) + 1)) {
    if (!refersToQuery(next)) continue;
    const expression =
      ts.isVariableStatement(next) && next.declarationList.declarations.length === 1
        ? next.declarationList.declarations[0].initializer
        : ts.isExpressionStatement(next) || ts.isReturnStatement(next)
          ? next.expression
          : undefined;
    if (!expression) return { steps: changes, opaque: true };
    const value = plain(expression);
    const awaited = ts.isAwaitExpression(value);
    let receiver = awaited ? plain(value.expression) : value;
    const steps: QueryStep[] = [];
    while (ts.isCallExpression(receiver)) {
      const called = methodName(receiver);
      const owner = receiverOf(receiver);
      if (!called || !owner || ts.isOptionalChain(receiver) || !declaredQueryMethod(receiver, checker))
        return { steps: changes, opaque: true };
      steps.unshift({ name: called, call: receiver });
      receiver = plain(owner);
    }
    if (!ts.isIdentifier(receiver) || resolvedDeclaration(receiver, checker) !== declaration)
      return { steps: changes, opaque: true };
    changes.push(...steps);
    if (awaited || steps.some((step) => step.name === 'exec' || step.name === 'then'))
      return { steps: changes, opaque: false, execution: next };
    if (ts.isReturnStatement(next)) return { steps: changes, opaque: !asyncReturn(next) };
    if (ts.isVariableStatement(next)) return { steps: changes, opaque: true };
    if (!steps.length) return { steps: changes, opaque: true };
  }
  return { steps: changes, opaque: false };
}

function scopeChange(
  step: QueryStep,
  queryFilter: Expression | undefined,
  activePath: string | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  priorStep?: QueryStep,
  priorStepIsFirst = false,
): 'trusted' | 'unscoped' | 'opaque' | undefined {
  const first = step.call.arguments[0];
  if (!first) return;
  if (activePath === scope.field && pathOperators.has(step.name)) {
    const operand = plain(first);
    const whereArgs = priorStep?.name === 'where' ? priorStep.call.arguments : undefined;
    const caller = priorStepIsFirst && whereArgs?.length === 1 && queryFilter && plain(queryFilter);
    const initial = caller && ts.isObjectLiteralExpression(caller) ? effectiveProperty(caller, scope.field) : undefined;
    const previousValue =
      whereArgs?.[1] ??
      (initial && initial !== 'unknown' && ts.isPropertyAssignment(initial) ? initial.initializer : undefined);
    if (
      step.name === 'in' &&
      whereArgs &&
      stringValue(whereArgs[0]) === scope.field &&
      previousValue &&
      scalar(checker.getTypeAtLocation(previousValue), false) &&
      ts.isArrayLiteralExpression(operand) &&
      operand.elements.length &&
      operand.elements.every((value) => ts.isStringLiteralLike(plain(value)) || ts.isNumericLiteral(plain(value)))
    )
      return 'unscoped';
    return 'opaque';
  }
  if (step.name === 'equals') {
    if (activePath !== scope.field) return;
    return scalar(checker.getTypeAtLocation(first), false) && trustedValue(first, scope, checker)
      ? 'trusted'
      : 'unscoped';
  }
  if (step.name === 'or') {
    const filter = queryFilter && plain(queryFilter);
    if (
      filter &&
      ts.isObjectLiteralExpression(filter) &&
      effectiveProperty(filter, '$or') &&
      !effectiveProperty(filter, scope.field)
    )
      return 'opaque';
    return;
  }
  if (!['where', 'merge', 'find', 'findOne'].includes(step.name)) return;
  const value = plain(first);
  if (ts.isObjectLiteralExpression(value)) {
    const field = effectiveProperty(value, scope.field);
    if (field === 'unknown') return 'opaque';
    if (field) return scopedFilter(value, scope, checker, mongoSyntax(scope.field)) ? 'trusted' : 'unscoped';
    if (effectiveProperty(value, '$or')) {
      const priorFilter = queryFilter && plain(queryFilter);
      if (!priorFilter || !ts.isObjectLiteralExpression(priorFilter) || !effectiveProperty(priorFilter, scope.field))
        return 'opaque';
    }
    return;
  }
  const path = stringValue(value);
  if (step.name !== 'where' || path === undefined) return 'opaque';
  if (path !== scope.field) return;
  const predicate = step.call.arguments[1];
  if (!predicate) return 'opaque';
  if (trustedValue(predicate, scope, checker) && scalar(checker.getTypeAtLocation(predicate), false)) return 'trusted';
  return 'unscoped';
}

function checkLaterClones(
  declaration: Expression,
  execution: Statement | undefined,
  model: ModelTarget,
  scope: ScopePolicy,
  context: SecurityRuleContext,
): void {
  const local = declaration.parent;
  const block = execution?.parent;
  if (
    !execution ||
    !block ||
    (!ts.isBlock(block) && !ts.isSourceFile(block)) ||
    !ts.isVariableDeclaration(local) ||
    !ts.isVariableDeclarationList(local.parent) ||
    !(local.parent.flags & ts.NodeFlags.Const)
  )
    return;
  const { checker } = context;
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && methodName(node) === 'clone' && declaredQueryMethod(node, checker)) {
      const receiver = receiverOf(node);
      if (receiver && ts.isIdentifier(receiver) && resolvedDeclaration(receiver, checker) === local) {
        const chain = chainedCalls(node, true);
        const end = outermostExpression(chain.at(-1)?.call ?? node);
        const stored = storedQuerySteps(end, checker);
        const steps = [...chain, ...stored.steps];
        const ran =
          stored.execution ||
          ts.isAwaitExpression(end.parent) ||
          steps.some(
            (step) => (step.name === 'exec' || step.name === 'then') && declaredQueryMethod(step.call, checker),
          );
        const finalReplacement = steps.findLastIndex(
          (step) => step.name === 'setQuery' && declaredQueryMethod(step.call, checker),
        );
        if (ran && finalReplacement >= 0) {
          const replacement = steps[finalReplacement].call;
          const filter = replacement.arguments[0];
          const lastCondition = steps
            .slice(finalReplacement + 1)
            .map((step) => scopeChange(step, filter, undefined, scope, checker))
            .findLast((state) => state !== undefined);
          const scoped = scopedFilter(filter, scope, checker, mongoSyntax(scope.field));
          if (lastCondition === 'unscoped' || (lastCondition !== 'trusted' && !scoped)) {
            context.report(
              replacement.expression,
              ruleId,
              scopeMessage(model.name, 'The cloned query replaces the configured scope filter before it executes.'),
              lastCondition === 'opaque' ? 'Verify the scope after the clone is reconfigured.' : undefined,
            );
          }
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  block.statements.slice(block.statements.indexOf(execution) + 1).forEach(visit);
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
  if (!declaredQueryMethod(call, context.checker)) return;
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
  const directChain = chainedCalls(call, true);
  const end = outermostExpression(directChain.at(-1)?.call ?? call);
  const stored = storedQuerySteps(end, context.checker);
  const chain = [...directChain, ...stored.steps];
  const hasFilter = !['create', 'insertMany', 'insertOne', 'aggregate', 'estimatedDocumentCount'].includes(operation);
  const replacedFilter = hasFilter
    ? chain.findLastIndex((step) => step.name === 'setQuery' && declaredQueryMethod(step.call, context.checker))
    : -1;
  const filterIndex = operation === 'distinct' ? 1 : 0;
  const filterArguments: (Expression | undefined)[] = [...call.arguments];
  if (replacedFilter >= 0) filterArguments[filterIndex] = chain[replacedFilter].call.arguments[0];
  const laterSteps = chain.slice(replacedFilter + 1);
  const immediateUse =
    ts.isAwaitExpression(end.parent) ||
    ts.isExpressionStatement(end.parent) ||
    directChain.at(-1)?.name === 'exec' ||
    directChain.at(-1)?.name === 'then';
  const hookOperation = operation === 'exists' ? 'findOne' : operation;
  const hook =
    model.compilation && hasFilter ? cachedScopeHook(model.compilation, hookOperation, scope, context) : undefined;
  const execIndex = chain.findIndex(
    (step) =>
      step.name === 'exec' && step.call.arguments.length === 0 && declaredQueryMethod(step.call, context.checker),
  );
  const hookSteps = execIndex >= 0 ? chain.slice(0, execIndex + 1) : chain;
  const provenHook =
    (operation === 'find' || operation === 'findOne') &&
    hook === 'trusted' &&
    // The third argument is query options, which can disable middleware.
    call.arguments.length <= 2 &&
    !call.arguments.some(ts.isSpreadElement) &&
    immediateUse &&
    hookSteps.every(
      (step) =>
        scopePreservingReads.has(step.name) &&
        (step.name !== 'exec' || step.call.arguments.length === 0) &&
        (declaredQueryMethod(step.call, context.checker) ||
          (step.name === 'then' &&
            typeFromPackage(context.checker.getTypeAtLocation(receiverOf(step.call) ?? step.call), packages, [
              'Query',
            ]))),
    ) &&
    !hasGlobalPlugin(context);
  const evidence = provenHook
    ? undefined
    : mongoEvidence(operation === 'exists' ? 'findOne' : operation, filterArguments, scope, context.checker, true);
  if (evidence) {
    // `Invoice.find().where({ organizationId })` adds its conditions after the call this check reads.
    const chainedFilter = laterSteps.some((step) => chainedConditions.has(step.name));
    const contextualReason =
      evidence.contextualReason ??
      (chainedFilter ? 'Chained query conditions need a separate scope review.' : undefined);
    context.report(site, ruleId, scopeMessage(model.name, evidence.detail), contextualReason);
    return;
  }
  if (
    operation === 'aggregate' &&
    chain.some(
      (step) =>
        ['lookup', 'graphLookup', 'unionWith', 'append', 'facet'].includes(step.name) &&
        declaredQueryMethod(step.call, context.checker),
    )
  ) {
    context.report(
      site,
      ruleId,
      scopeMessage(model.name, 'Verify scope in fluent aggregation stages.'),
      'Fluent foreign or composed stages need separate scope review.',
    );
    return;
  }
  if (hook === 'replaced') {
    context.report(
      site,
      ruleId,
      scopeMessage(model.name, 'Verify the filter applied by query middleware.'),
      'A visible query hook replaces the caller filter without proving the configured scope.',
    );
    return;
  }
  if (hasFilter && !provenHook) {
    checkLaterClones(end, stored.execution, model, scope, context);
    const parent = end.parent;
    const escapedContainer =
      ts.isPropertyAssignment(parent) ||
      ts.isPropertyDeclaration(parent) ||
      ts.isArrayLiteralExpression(parent) ||
      ts.isSpreadElement(parent) ||
      (ts.isBinaryExpression(parent) && parent.right === end && !ts.isIdentifier(parent.left));
    const escapedInline =
      escapedContainer ||
      (ts.isReturnStatement(end.parent) && !asyncReturn(end.parent)) ||
      (ts.isCallExpression(end.parent) && end.parent.arguments.some((argument) => argument === end));
    if (stored.opaque || escapedInline || directChain.some((step) => step.name === '')) {
      context.report(
        site,
        ruleId,
        scopeMessage(model.name, 'Verify the filter when the stored query executes.'),
        'The stored query passes through control flow or an unsupported use.',
      );
      return;
    }
    let activePath: string | undefined;
    const changed = laterSteps
      .map((step, index) => {
        if (step.name === 'where') activePath = stringValue(step.call.arguments[0]) ?? activePath;
        return scopeChange(
          step,
          filterArguments[filterIndex],
          activePath,
          scope,
          context.checker,
          laterSteps[index - 1],
          index === 1,
        );
      })
      .findLast((state) => state !== undefined);
    if (changed && changed !== 'trusted') {
      context.report(
        site,
        ruleId,
        scopeMessage(model.name, 'A chained condition changes the scope of the query. Verify the final filter.'),
        changed === 'opaque' ? 'Chained query conditions need a separate scope review.' : undefined,
      );
      return;
    }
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
