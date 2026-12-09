// error-stack-in-response and database-error-in-response through framework response helpers: Hono
// context writers, SvelteKit and Remix/React Router `json`/`data`/`error`, h3 `createError` and
// handler results, and values returned from Next server actions.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler, isServerAction } from '../../performance/request/request-handlers.js';
import {
  constInitializer,
  directGetterValue,
  isPrimitiveGetter,
  referencesOf,
  staticFalsy,
  staticMemberName,
  staticPropertyName,
  symbolOf,
} from '../../shared/analysis/ast-semantics.js';
import { declaringPackage } from '../../shared/analysis/logger-libraries.js';
import { stableConstValue } from '../../shared/analysis/stable-const-value.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { importedFrom } from '../bindings.js';
import { checkBody, checkDatabaseBody, checkStackReads, underNonProductionGuard } from './error-responses.js';
import { isHonoErrorHandler } from './hono-apps.js';
import { unwrap, unwrapAwaited, findProperty, isFullyLiteral } from './literals.js';
import { isSuppressedPayloadNode, localResponseContext } from './local-response-payload.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  ReturnStatement,
  ShorthandPropertyAssignment,
  Statement,
} from 'typescript';
import type { CheckerAdapter, ModuleBinding, SecurityRuleContext } from '../../shared/types.js';

const serverErrorStatusMinimum = 500;
const honoWriters = new Set(['json', 'text', 'html', 'body']);
const svelteKitModule = '@sveltejs/kit';
const remixModule = /^(?:@remix-run\/(?:node|cloudflare|deno|server-runtime)|react-router)$/;
const remixResponders = new Set(['json', 'data']);
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const h3HandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
// Nuxt auto-imports h3 helpers inside `server/`, so they carry no import there.
const nuxtServerFile = /(?:^|[\\/])server[\\/]/;
// Nuxt writes global declarations for its auto-imports under `.nuxt/`.
const nuxtGeneratedFile = /(?:^|\/)\.nuxt\//;
// h3 serializes `data` only; `cause` stays on the server.
const h3DataProperty = 'data';
const h3ServerOnlyProperty = 'cause';
const h3StatusProperties = ['statusCode', 'status'];
const maxPayloadDepth = 6;

// A literal 5xx or no status (the 200 default) keeps the database check; a 4xx or a computed status
// is a mapped error.
function isServerErrorOrUnset(status: Expression | undefined): boolean {
  const node = unwrap(status);
  if (!node) return true;
  if (ts.isNumericLiteral(node)) return Number(node.text) >= serverErrorStatusMinimum;
  if (!ts.isObjectLiteralExpression(node)) return false;
  const found = findProperty(node, 'status');
  return found ? isServerErrorOrUnset(found.value) : isFullyLiteral(node);
}

function checkResponse(body: Expression | undefined, status: Expression | undefined, context: SecurityRuleContext) {
  if (!body) return;
  const checkDatabase = isServerErrorOrUnset(status);
  checkBody(body, context);
  if (checkDatabase) checkDatabaseBody(body, context);
  checkScalarInitializers(body, checkDatabase, context);
}

function checkResolvedScalar(
  node: ShorthandPropertyAssignment | Identifier,
  origin: Node,
  checkDatabase: boolean,
  seen: Set<Expression>,
  context: SecurityRuleContext,
) {
  if (isSuppressedPayloadNode(origin, context)) return;
  const id = ts.isShorthandPropertyAssignment(node) ? node.name : node;
  const resolved = localConst(id, context);
  if (resolved === id || seen.has(resolved)) return;
  seen.add(resolved);
  if (!underNonProductionGuard(node)) {
    checkStackReads(resolved, context);
    if (checkDatabase) checkDatabaseBody(resolved, context);
  }
  return resolved;
}

function visitScalarNode(
  node: Node,
  checkDatabase: boolean,
  seen: Set<Expression>,
  context: SecurityRuleContext,
  origin?: Node,
): void {
  if (ts.isFunctionLike(node)) return;
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    visitScalarNode(node.expression, checkDatabase, seen, context, origin);
    if (ts.isElementAccessExpression(node))
      visitScalarNode(node.argumentExpression, checkDatabase, seen, context, origin);
    return;
  }
  if (ts.isPropertyAssignment(node)) {
    visitScalarNode(node.initializer, checkDatabase, seen, context, origin);
    return;
  }
  if (ts.isShorthandPropertyAssignment(node) || ts.isIdentifier(node)) {
    const scalarOrigin = origin ?? node;
    const resolved = checkResolvedScalar(node, scalarOrigin, checkDatabase, seen, context);
    if (resolved) visitScalarNode(resolved, checkDatabase, seen, context, scalarOrigin);
    return;
  }
  ts.forEachChild(node, (child) => {
    visitScalarNode(child, checkDatabase, seen, context, origin);
  });
}

function checkScalarInitializers(body: Expression, checkDatabase: boolean, context: SecurityRuleContext) {
  if (underNonProductionGuard(body)) return;
  visitScalarNode(body, checkDatabase, new Set<Expression>([body]), context);
}

// `c` in a Hono route handler `(c) => ...`, or in an error handler `app.onError((err, c) => ...)`.
function isHonoContext(receiver: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration)) return false;
  const handler = declaration.parent;
  const position = handler.parameters.indexOf(declaration);
  if (position === 0) return isHonoHandler(handler);
  return position === 1 && isHonoErrorHandler(handler, context);
}

// The module export a callee names: an imported helper, or a member of a namespace import
// (`kit.json`, `h3.createError`).
function helperBinding(callee: Expression, context: SecurityRuleContext): ModuleBinding | undefined {
  if (!ts.isPropertyAccessExpression(callee)) return importedFrom(callee, context.checker);
  const namespace = importedFrom(unwrap(callee.expression), context.checker);
  return namespace?.exported === '*' ? { module: namespace.module, exported: callee.name.text } : undefined;
}

// A Nuxt auto-import has no declaration, or only the global ones Nuxt generates under `.nuxt/`.
function isNuxtAutoImport(callee: Expression, context: SecurityRuleContext): callee is Identifier {
  if (!ts.isIdentifier(callee) || !nuxtServerFile.test(callee.getSourceFile().fileName)) return false;
  const declarations = context.checker.getSymbolAtLocation(callee)?.declarations ?? [];
  return declarations.every((declaration) =>
    nuxtGeneratedFile.test(normalizeSlashes(declaration.getSourceFile().fileName)),
  );
}

// The h3 helper a callee names: imported from h3/Nitro, or auto-imported in a Nuxt `server/` file.
function h3HelperName(callee: Expression, context: SecurityRuleContext) {
  const binding = helperBinding(callee, context);
  if (binding) return h3Modules.has(binding.module) ? binding.exported : undefined;
  return isNuxtAutoImport(callee, context) ? callee.text : undefined;
}

// Follow the bounded local aliases of an object or array passed to a response helper.
function localConst(value: Expression, context: SecurityRuleContext): Expression {
  let node = unwrap(value);
  for (let depth = 0; depth < maxPayloadDepth && ts.isIdentifier(node); depth++) {
    const initializer = constInitializer(node, context.checker);
    if (!initializer) break;
    node = initializer;
  }
  return node;
}

function localPayload(value: Expression, context: SecurityRuleContext): Expression {
  const node = localConst(value, context);
  return ts.isObjectLiteralExpression(node) || ts.isArrayLiteralExpression(node) ? node : unwrap(value);
}

// Reading a local const, a primitive literal, or a direct inline object/array cannot invoke other
// accessors before the copy.
function isReadableSpreadProperty(property: ObjectLiteralElementLike, checker: CheckerAdapter): boolean {
  if (!ts.isGetAccessorDeclaration(property) || isPrimitiveGetter(property)) return true;
  const result = directGetterValue(property);
  const value = result && unwrap(result);
  if (!value) return false;
  if (ts.isIdentifier(value)) return constInitializer(value, checker) !== undefined;
  if (ts.isObjectLiteralExpression(value))
    return value.properties.every((entry) => isReadableSpreadProperty(entry, checker));
  return ts.isArrayLiteralExpression(value);
}

function* createErrorProperties(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  depth = 0,
  visited = new Set<ObjectLiteralExpression>(),
): Generator<ObjectLiteralElementLike> {
  if (visited.has(options)) return;
  visited.add(options);
  try {
    for (const property of options.properties.toReversed()) {
      if (ts.isSpreadAssignment(property) && depth < maxPayloadDepth) {
        const spread = stableConstValue(property.expression, context.checker);
        if (
          spread &&
          ts.isObjectLiteralExpression(spread) &&
          spread.properties.every((entry) => isReadableSpreadProperty(entry, context.checker))
        ) {
          yield* createErrorProperties(spread, context, depth + 1, visited);
          continue;
        }
      }
      yield property;
    }
  } finally {
    visited.delete(options);
  }
}

function optionValue(property: ObjectLiteralElementLike): Expression | undefined {
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  return directGetterValue(property);
}

function primaryH3Status(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const signature = checker.getResolvedSignature(call)?.declaration;
  if (!signature || declaringPackage(signature) !== 'h3') return;
  const result = checker.getTypeAtLocation(call).getSymbol();
  const declaration = result?.valueDeclaration;
  if (!declaration || declaringPackage(declaration) !== 'h3') return;
  if (result.name === 'H3Error') return 'statusCode';
  if (result.name === 'HTTPError') return 'status';
}

function h3OptionsCanOverwrite(property: ObjectLiteralElementLike, key: string | undefined): boolean {
  return (
    ts.isSpreadAssignment(property) ||
    (key === undefined && !!property.name && ts.isComputedPropertyName(property.name))
  );
}

function inspectCreateErrorOptions(options: ObjectLiteralExpression, context: SecurityRuleContext) {
  const writtenKeys = new Set<string>();
  const statuses = new Map<string, Expression | 'unknown'>();
  const keyedOptions = new Map<string, Expression>();
  const unkeyedOptions: Expression[] = [];
  let data: Expression | undefined;
  for (const property of createErrorProperties(options, context)) {
    const key = staticPropertyName(property.name);
    // An unreadable spread or computed key can override either status alias, but cannot be proven
    // to overwrite an earlier `data` field.
    if (h3OptionsCanOverwrite(property, key)) {
      for (const name of h3StatusProperties.filter((name) => !writtenKeys.has(name))) {
        statuses.set(name, 'unknown');
        writtenKeys.add(name);
      }
    }
    if (key !== undefined) {
      if (writtenKeys.has(key)) continue;
      writtenKeys.add(key);
    }
    const value = optionValue(property);
    if (key === h3DataProperty) data = value;
    else if (key !== undefined && h3StatusProperties.includes(key)) {
      const status = value && localConst(value, context);
      if (!status || !staticFalsy(status, context.checker)) statuses.set(key, status ?? 'unknown');
    } else if (
      key !== h3ServerOnlyProperty &&
      (ts.isPropertyAssignment(property) ||
        ts.isShorthandPropertyAssignment(property) ||
        ts.isGetAccessorDeclaration(property)) &&
      value
    ) {
      if (key !== undefined) keyedOptions.set(key, value);
      else unkeyedOptions.push(value);
    }
  }
  return { data, statuses, keyedOptions, unkeyedOptions };
}

type OptionWriteStep =
  | { kind: 'assign'; key: string; value: Expression }
  | { kind: 'if'; thenSteps: OptionWriteStep[]; elseSteps: OptionWriteStep[] }
  | { kind: 'switch'; clauses: Array<{ steps: OptionWriteStep[]; breaks: boolean; isDefault: boolean }> };

interface LocalCreateErrorOptions {
  options: ObjectLiteralExpression;
  steps: OptionWriteStep[];
}

interface WriteCollector {
  trackedDeclarations: Set<Node>;
  writeRefs: Set<Identifier>;
  checker: CheckerAdapter;
}

function recordAssignmentStep(node: Expression, collector: WriteCollector): OptionWriteStep | undefined {
  const assignment = unwrap(node);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = unwrap(assignment.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  const object = unwrap(target.expression);
  if (!ts.isIdentifier(object)) return;
  const targetDeclaration = symbolOf(object, collector.checker)?.valueDeclaration;
  if (!targetDeclaration || !collector.trackedDeclarations.has(targetDeclaration)) return;
  const key = staticMemberName(target);
  if (!key || key === '__proto__') return;
  collector.writeRefs.add(object);
  return { kind: 'assign', key, value: assignment.right };
}

function clauseTerminates(statements: readonly Statement[]): boolean {
  const last = statements[statements.length - 1];
  return Boolean(
    last &&
    (ts.isBreakStatement(last) ||
      ts.isReturnStatement(last) ||
      ts.isThrowStatement(last) ||
      ts.isContinueStatement(last)),
  );
}

function collectOptionSteps(node: Node, collector: WriteCollector): OptionWriteStep[] {
  if (ts.isFunctionLike(node)) return [];
  if (ts.isExpressionStatement(node)) {
    const step = recordAssignmentStep(node.expression, collector);
    return step ? [step] : [];
  }
  if (ts.isBlock(node)) {
    return node.statements.flatMap((statement) => collectOptionSteps(statement, collector));
  }
  if (ts.isLabeledStatement(node)) {
    return collectOptionSteps(node.statement, collector);
  }
  if (ts.isIfStatement(node)) {
    const thenSteps = collectOptionSteps(node.thenStatement, collector);
    const elseSteps = node.elseStatement ? collectOptionSteps(node.elseStatement, collector) : [];
    return thenSteps.length || elseSteps.length ? [{ kind: 'if', thenSteps, elseSteps }] : [];
  }
  if (ts.isSwitchStatement(node)) {
    const clauses = node.caseBlock.clauses.map((clause) => ({
      steps: clause.statements.flatMap((statement) => collectOptionSteps(statement, collector)),
      breaks: clauseTerminates(clause.statements),
      isDefault: ts.isDefaultClause(clause),
    }));
    return clauses.some((clause) => clause.steps.length > 0) ? [{ kind: 'switch', clauses }] : [];
  }
  return [];
}

function collectAliasDeclarations(
  statement: Statement,
  trackedDeclarations: Set<Node>,
  trackedNames: Identifier[],
  writeRefs: Set<Identifier>,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const)) return false;
  let aliasHandled = false;
  for (const aliasDecl of statement.declarationList.declarations) {
    const init = aliasDecl.initializer && unwrap(aliasDecl.initializer);
    if (!ts.isIdentifier(aliasDecl.name) || !init || !ts.isIdentifier(init)) continue;
    const targetDecl = symbolOf(init, checker)?.valueDeclaration;
    if (!targetDecl || !trackedDeclarations.has(targetDecl)) continue;
    trackedDeclarations.add(aliasDecl);
    trackedNames.push(aliasDecl.name);
    writeRefs.add(init);
    aliasHandled = true;
  }
  return aliasHandled;
}

function resolveLocalCreateErrorOptions(
  input: Expression,
  call: CallExpression,
  context: SecurityRuleContext,
): LocalCreateErrorOptions | undefined {
  const ref = unwrap(input);
  if (!ts.isIdentifier(ref)) return;
  const declaration = symbolOf(ref, context.checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  if (declaration.getSourceFile() !== ref.getSourceFile()) return;
  if (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) return;
  if (!declaration.initializer) return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const)) return;
  const declared = list.parent;
  if (!ts.isVariableStatement(declared) || !ts.isBlock(declared.parent)) return;
  const used = ts.findAncestor(call, (node: Node) => node.parent === declared.parent);
  if (!used) return;
  const options = stableConstValue(declaration.initializer, context.checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const statements = declared.parent.statements;
  const start = statements.indexOf(declared) + 1;
  const end = statements.findIndex((statement) => statement === used);
  if (start < 1 || end < start) return;
  const trackedDeclarations = new Set<Node>([declaration]);
  const trackedNames: Identifier[] = [declaration.name];
  const steps: OptionWriteStep[] = [];
  const writeRefs = new Set<Identifier>();
  const collector: WriteCollector = { trackedDeclarations, writeRefs, checker: context.checker };
  for (const statement of statements.slice(start, end)) {
    if (collectAliasDeclarations(statement, trackedDeclarations, trackedNames, writeRefs, context.checker)) continue;
    steps.push(...collectOptionSteps(statement, collector));
  }
  const unverified = trackedNames.some((name) =>
    referencesOf(name, ref.getSourceFile(), context.checker).some(
      (reference) =>
        reference !== ref &&
        !writeRefs.has(reference) &&
        !ts.isSpreadAssignment(reference.parent) &&
        !ts.isSpreadElement(reference.parent) &&
        !ts.isTypeOfExpression(reference.parent),
    ),
  );
  if (unverified) return;
  return { options, steps };
}

interface CreateErrorState {
  data: Expression | undefined;
  statuses: Map<string, Expression | 'unknown'>;
  keyedOptions: Map<string, Expression>;
}

const maxCreateErrorStates = 64;

function cloneCreateErrorState(state: CreateErrorState): CreateErrorState {
  return {
    data: state.data,
    statuses: new Map(state.statuses),
    keyedOptions: new Map(state.keyedOptions),
  };
}

function assignedCreateErrorData(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const candidate = unwrap(value);
  if (!ts.isIdentifier(candidate) || !constInitializer(candidate, checker)) return value;
  return stableConstValue(candidate, checker);
}

function applyCreateErrorAssign(
  key: string,
  value: Expression,
  state: CreateErrorState,
  context: SecurityRuleContext,
): void {
  if (key === h3DataProperty) {
    state.data = assignedCreateErrorData(value, context.checker);
    return;
  }
  if (h3StatusProperties.includes(key)) {
    const status = localConst(value, context);
    if (staticFalsy(status, context.checker)) state.statuses.delete(key);
    else state.statuses.set(key, status);
    return;
  }
  if (key !== h3ServerOnlyProperty) state.keyedOptions.set(key, value);
}

function executeSwitchStep(
  clauses: readonly { steps: OptionWriteStep[]; breaks: boolean; isDefault: boolean }[],
  states: CreateErrorState[],
  context: SecurityRuleContext,
): CreateErrorState[] | undefined {
  const resultStates: CreateErrorState[] = [];
  let hasDefault = false;
  let fallthroughStates: CreateErrorState[] = [];
  for (const clause of clauses) {
    if (clause.isDefault) hasDefault = true;
    const entryStates = [...states.map(cloneCreateErrorState), ...fallthroughStates];
    if (entryStates.length > maxCreateErrorStates) return;
    const nextStates = executeOptionSteps(clause.steps, entryStates, context);
    if (!nextStates) return;
    if (clause.breaks) {
      resultStates.push(...nextStates);
      fallthroughStates = [];
    } else {
      fallthroughStates = nextStates;
    }
  }
  resultStates.push(...fallthroughStates);
  if (!hasDefault) resultStates.push(...states);
  return resultStates;
}

function executeOptionSteps(
  steps: readonly OptionWriteStep[],
  initialStates: CreateErrorState[],
  context: SecurityRuleContext,
): CreateErrorState[] | undefined {
  let states = initialStates;
  for (const step of steps) {
    if (step.kind === 'assign') {
      for (const state of states) applyCreateErrorAssign(step.key, step.value, state, context);
      continue;
    }
    if (step.kind === 'if') {
      const thenStates = executeOptionSteps(step.thenSteps, states.map(cloneCreateErrorState), context);
      const elseStates = executeOptionSteps(step.elseSteps, states.map(cloneCreateErrorState), context);
      if (!thenStates || !elseStates) return;
      states = [...thenStates, ...elseStates];
    } else {
      const switched = executeSwitchStep(step.clauses, states, context);
      if (!switched) return;
      states = switched;
    }
    if (states.length > maxCreateErrorStates) return;
  }
  return states;
}

function isServerErrorState(
  call: CallExpression,
  statuses: Map<string, Expression | 'unknown'>,
  checker: CheckerAdapter,
): boolean {
  // The default is 500. The preferred alias differs between h3's two error implementations.
  const primary = statuses.size > 1 ? primaryH3Status(call, checker) : undefined;
  const effective = primary ? statuses.get(primary) : undefined;
  const candidates = effective === undefined ? statuses.values() : [effective];
  return [...candidates].every((status) => status !== 'unknown' && isServerErrorOrUnset(status));
}

function checkCreateErrorOptions(
  call: CallExpression,
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  steps: OptionWriteStep[] = [],
) {
  const inspected = inspectCreateErrorOptions(options, context);
  const initialState: CreateErrorState = {
    data: inspected.data,
    statuses: inspected.statuses,
    keyedOptions: inspected.keyedOptions,
  };
  const states = executeOptionSteps(steps, [initialState], context);
  if (!states) return;
  const publicOptionValues = new Set<Expression>(inspected.unkeyedOptions);
  for (const state of states) {
    for (const value of state.keyedOptions.values()) publicOptionValues.add(value);
  }
  for (const value of publicOptionValues) {
    const resolved = localConst(value, context);
    checkStackReads(resolved, context);
    if (resolved !== value) checkStackReads(value, context);
  }
  const checkedData = new Map<Expression, Set<boolean>>();
  for (const state of states) {
    if (!state.data) continue;
    const checkDatabase = isServerErrorState(call, state.statuses, context.checker);
    let seenFlags = checkedData.get(state.data);
    if (!seenFlags) {
      seenFlags = new Set<boolean>();
      checkedData.set(state.data, seenFlags);
    }
    if (seenFlags.has(checkDatabase)) continue;
    seenFlags.add(checkDatabase);
    const body = localPayload(state.data, context);
    const response = localResponseContext(body, state.data, context);
    checkBody(body, response);
    if (checkDatabase) checkDatabaseBody(body, response);
    checkScalarInitializers(body, checkDatabase, response);
  }
}

// `createError({ statusMessage, data })`: the stack anywhere, and a whole error or, unless the status
// is a literal 4xx, a database error only in `data`.
function checkCreateError(call: CallExpression, input: Expression | undefined, context: SecurityRuleContext) {
  if (!input) return;
  const stable = stableConstValue(input, context.checker);
  if (stable) {
    if (ts.isObjectLiteralExpression(stable)) return checkCreateErrorOptions(call, stable, context);
    if (!ts.isIdentifier(stable)) checkStackReads(stable, context);
    return;
  }
  const local = resolveLocalCreateErrorOptions(input, call, context);
  if (local) return checkCreateErrorOptions(call, local.options, context, local.steps);
  const node = localConst(input, context);
  if (!ts.isObjectLiteralExpression(node) && !ts.isIdentifier(node)) checkStackReads(node, context);
}

function checkImportedHelper(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const binding = helperBinding(callee, context);
  const [first, second] = call.arguments;
  if (binding?.module === svelteKitModule) {
    if (binding.exported === 'json') checkResponse(first, second, context);
    else if (binding.exported === 'error') checkResponse(second, first, context);
    return;
  }
  if (binding && remixModule.test(binding.module) && remixResponders.has(binding.exported ?? ''))
    return checkResponse(first, second, context);
  if (h3HelperName(callee, context) === 'createError') checkCreateError(call, first, context);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (
    ts.isPropertyAccessExpression(callee) &&
    honoWriters.has(callee.name.text) &&
    isHonoContext(unwrap(callee.expression), context)
  )
    return checkResponse(call.arguments[0], call.arguments[1], context);
  checkImportedHelper(call, context);
}

function isH3Handler(handler: Node, context: SecurityRuleContext) {
  const registration = handler.parent;
  if (!ts.isCallExpression(registration) || registration.arguments[0] !== handler) return false;
  const name = h3HelperName(unwrap(registration.expression), context);
  return name !== undefined && h3HandlerFactories.has(name);
}

// A value returned from a server action or an h3 handler is the response body. Returned calls are
// left to the call checks, and h3 turns a returned Error into its own masked error response.
function checkReturnedValue(value: Expression | undefined, handler: Node, context: SecurityRuleContext) {
  const returned = unwrapAwaited(value);
  if (!returned || ts.isCallExpression(returned) || ts.isNewExpression(returned)) return;
  if (underNonProductionGuard(returned)) return;
  const resolved = localConst(returned, context);
  const body = ts.isObjectLiteralExpression(resolved) || ts.isArrayLiteralExpression(resolved) ? resolved : returned;
  if (
    !isServerAction(handler) &&
    (!isH3Handler(handler, context) ||
      ts.isIdentifier(resolved) ||
      ts.isCallExpression(resolved) ||
      ts.isNewExpression(resolved))
  )
    return;
  checkResponse(body, undefined, localResponseContext(body, returned, context));
}

function checkReturn(node: ReturnStatement, context: SecurityRuleContext) {
  const handler = ts.findAncestor(node.parent, ts.isFunctionLike);
  if (handler) checkReturnedValue(node.expression, handler, context);
}

function checkArrowBody(node: ArrowFunction, context: SecurityRuleContext) {
  if (!ts.isBlock(node.body)) checkReturnedValue(node.body, node, context);
}

export { checkCall, checkReturn, checkArrowBody };
