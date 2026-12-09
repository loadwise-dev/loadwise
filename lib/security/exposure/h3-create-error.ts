// h3 `createError` option inspection and control-flow replay for `error-stack-in-response` and
// `database-error-in-response`.
import { ts } from '../../performance/engine/compiler.js';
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
import { checkBody, checkDatabaseBody, checkStackReads, underNonProductionGuard } from './error-responses.js';
import { unwrap } from './literals.js';
import { localResponseContext } from './local-response-payload.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  IfStatement,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  Statement,
  SwitchStatement,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

// h3 serializes `data` only; `cause` stays on the server.
const h3DataProperty = 'data';
const h3ServerOnlyProperty = 'cause';
const h3StatusProperties = ['statusCode', 'status'];
const maxPayloadDepth = 6;
const maxCreateErrorStates = 64;

interface CreateErrorHelpers {
  isServerErrorOrUnset: (status: Expression | undefined) => boolean;
  localConst: (value: Expression, context: SecurityRuleContext) => Expression;
  localPayload: (value: Expression, context: SecurityRuleContext) => Expression;
  checkScalarInitializers: (body: Expression, checkDatabase: boolean, context: SecurityRuleContext) => void;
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

interface CreateErrorProperty {
  property: ObjectLiteralElementLike;
  // Object spread copies own enumerable values through the source accessors into writable data
  // properties, so a spread getter is a data write rather than an accessor on the options object.
  fromSpread: boolean;
}

function* createErrorProperties(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  depth = 0,
  visited = new Set<ObjectLiteralExpression>(),
): Generator<CreateErrorProperty> {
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
          for (const inner of createErrorProperties(spread, context, depth + 1, visited))
            yield { property: inner.property, fromSpread: true };
          continue;
        }
      }
      yield { property, fromSpread: false };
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

// A spread and a computed key write data properties, both of which stay writable, so neither can make
// a later `options.data = ...` a no-op. Only an accessor under an unresolved computed key could be
// `get data()`/`set data()`, which no assignment can replace.
function h3OptionsCanHideDataAccessor(property: ObjectLiteralElementLike, key: string | undefined): boolean {
  if (key !== undefined || !property.name || !ts.isComputedPropertyName(property.name)) return false;
  return ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property);
}

interface InspectedDataState {
  data: Expression | undefined;
  dataWritable: boolean | undefined;
  dataAccessorOnly: boolean;
}

function inspectDataProperty(
  property: ObjectLiteralElementLike,
  writtenKeys: Set<string>,
  state: InspectedDataState,
  fromSpread: boolean,
): void {
  if (fromSpread) {
    // The spread copies the source value (the getter result, or `undefined` for a bare setter) into a
    // writable data property of the options object.
    writtenKeys.add(h3DataProperty);
    state.dataWritable ??= true;
    if (!state.dataAccessorOnly) state.data = optionValue(property);
    return;
  }
  if (ts.isSetAccessorDeclaration(property)) {
    state.dataWritable ??= false;
    state.dataAccessorOnly = true;
    return;
  }
  writtenKeys.add(h3DataProperty);
  if (ts.isGetAccessorDeclaration(property)) {
    state.dataWritable ??= false;
    state.data = optionValue(property);
    return;
  }
  if (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) {
    if (state.dataAccessorOnly) return;
    state.dataWritable ??= true;
    state.data = optionValue(property);
    return;
  }
  state.dataWritable ??= false;
}

function inspectCreateErrorOptions(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  helpers: CreateErrorHelpers,
) {
  const writtenKeys = new Set<string>();
  const statuses = new Map<string, Expression | 'unknown'>();
  const keyedOptions = new Map<string, Expression>();
  const unkeyedOptions: Expression[] = [];
  const dataState: InspectedDataState = { data: undefined, dataWritable: undefined, dataAccessorOnly: false };
  for (const { property, fromSpread } of createErrorProperties(options, context)) {
    const key = staticPropertyName(property.name);
    // An unreadable spread or computed key can override either status alias, but cannot be proven
    // to overwrite an earlier `data` field. Only a computed accessor can leave `data` read-only.
    if (h3OptionsCanOverwrite(property, key)) {
      if (h3OptionsCanHideDataAccessor(property, key)) dataState.dataWritable ??= false;
      for (const name of h3StatusProperties.filter((name) => !writtenKeys.has(name))) {
        statuses.set(name, 'unknown');
        writtenKeys.add(name);
      }
    }
    if (key === h3DataProperty && !writtenKeys.has(key)) {
      inspectDataProperty(property, writtenKeys, dataState, fromSpread);
      continue;
    }
    if (key !== undefined) {
      if (writtenKeys.has(key)) continue;
      writtenKeys.add(key);
    }
    const value = optionValue(property);
    if (key !== undefined && h3StatusProperties.includes(key)) {
      const status = value && helpers.localConst(value, context);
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
  return {
    data: dataState.data,
    dataWritable: dataState.dataWritable ?? true,
    statuses,
    keyedOptions,
    unkeyedOptions,
  };
}

type OptionWriteStep =
  | { kind: 'assign'; key: string; value: Expression }
  | { kind: 'exit' }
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

function collectStatementListSteps(statements: readonly Statement[], collector: WriteCollector): OptionWriteStep[] {
  const steps: OptionWriteStep[] = [];
  for (const statement of statements) {
    const next = collectOptionSteps(statement, collector);
    steps.push(...next);
    if (next.some((step) => step.kind === 'exit')) break;
  }
  return steps;
}

function collectIfSteps(node: IfStatement, collector: WriteCollector): OptionWriteStep[] {
  const condition = unwrap(node.expression);
  if (condition.kind === ts.SyntaxKind.TrueKeyword) return collectOptionSteps(node.thenStatement, collector);
  if (condition.kind === ts.SyntaxKind.FalseKeyword)
    return node.elseStatement ? collectOptionSteps(node.elseStatement, collector) : [];
  const thenSteps = collectOptionSteps(node.thenStatement, collector);
  const elseSteps = node.elseStatement ? collectOptionSteps(node.elseStatement, collector) : [];
  return thenSteps.length || elseSteps.length ? [{ kind: 'if', thenSteps, elseSteps }] : [];
}

function collectSwitchSteps(node: SwitchStatement, collector: WriteCollector): OptionWriteStep[] {
  const clauses = node.caseBlock.clauses.map((clause) => ({
    steps: collectStatementListSteps(clause.statements, collector),
    breaks: clauseTerminates(clause.statements),
    isDefault: ts.isDefaultClause(clause),
  }));
  return clauses.some((clause) => clause.steps.length > 0) ? [{ kind: 'switch', clauses }] : [];
}

function collectOptionSteps(node: Node, collector: WriteCollector): OptionWriteStep[] {
  if (ts.isFunctionLike(node)) return [];
  if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) return [{ kind: 'exit' }];
  if (ts.isExpressionStatement(node)) {
    const step = recordAssignmentStep(node.expression, collector);
    return step ? [step] : [];
  }
  if (ts.isBlock(node)) return collectStatementListSteps(node.statements, collector);
  if (ts.isLabeledStatement(node)) return collectOptionSteps(node.statement, collector);
  if (ts.isIfStatement(node)) return collectIfSteps(node, collector);
  if (ts.isSwitchStatement(node)) return collectSwitchSteps(node, collector);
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
  dataWritable: boolean;
  statuses: Map<string, Expression | 'unknown'>;
  keyedOptions: Map<string, Expression>;
}

function cloneCreateErrorState(state: CreateErrorState): CreateErrorState {
  return {
    data: state.data,
    dataWritable: state.dataWritable,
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
  helpers: CreateErrorHelpers,
): void {
  if (key === h3DataProperty) {
    if (state.dataWritable) state.data = assignedCreateErrorData(value, context.checker);
    return;
  }
  if (h3StatusProperties.includes(key)) {
    const status = helpers.localConst(value, context);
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
  helpers: CreateErrorHelpers,
): CreateErrorState[] | undefined {
  const resultStates: CreateErrorState[] = [];
  let hasDefault = false;
  let fallthroughStates: CreateErrorState[] = [];
  for (const clause of clauses) {
    if (clause.isDefault) hasDefault = true;
    const entryStates = [...states.map(cloneCreateErrorState), ...fallthroughStates];
    if (entryStates.length > maxCreateErrorStates) return;
    const nextStates = executeOptionSteps(clause.steps, entryStates, context, helpers);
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
  helpers: CreateErrorHelpers,
): CreateErrorState[] | undefined {
  let states = initialStates;
  for (const step of steps) {
    if (step.kind === 'exit') return [];
    if (step.kind === 'assign') {
      for (const state of states) applyCreateErrorAssign(step.key, step.value, state, context, helpers);
      continue;
    }
    if (step.kind === 'if') {
      const thenStates = executeOptionSteps(step.thenSteps, states.map(cloneCreateErrorState), context, helpers);
      const elseStates = executeOptionSteps(step.elseSteps, states.map(cloneCreateErrorState), context, helpers);
      if (!thenStates || !elseStates) return;
      states = [...thenStates, ...elseStates];
    } else {
      const switched = executeSwitchStep(step.clauses, states, context, helpers);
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
  helpers: CreateErrorHelpers,
): boolean {
  // The default is 500. The preferred alias differs between h3's two error implementations.
  const primary = statuses.size > 1 ? primaryH3Status(call, checker) : undefined;
  const effective = primary ? statuses.get(primary) : undefined;
  const candidates = effective === undefined ? statuses.values() : [effective];
  return [...candidates].every((status) => status !== 'unknown' && helpers.isServerErrorOrUnset(status));
}

function checkCreateErrorData(
  data: Expression,
  checkDatabase: boolean,
  context: SecurityRuleContext,
  helpers: CreateErrorHelpers,
): void {
  const dataNode = unwrap(data);
  if (!ts.isIdentifier(dataNode)) {
    const body = helpers.localPayload(data, context);
    const response = localResponseContext(body, data, context);
    checkBody(body, response);
    if (checkDatabase) checkDatabaseBody(body, response);
    helpers.checkScalarInitializers(body, checkDatabase, response);
    return;
  }
  const stable = stableConstValue(dataNode, context.checker);
  if (stable) {
    const body = ts.isObjectLiteralExpression(stable) || ts.isArrayLiteralExpression(stable) ? stable : dataNode;
    checkBody(body, context);
    if (checkDatabase) checkDatabaseBody(body, context);
    helpers.checkScalarInitializers(body, checkDatabase, context);
    return;
  }
  const candidate = helpers.localPayload(dataNode, context);
  const response = localResponseContext(candidate, dataNode, context);
  if (response !== context) {
    checkBody(candidate, response);
    if (checkDatabase) checkDatabaseBody(candidate, response);
    helpers.checkScalarInitializers(candidate, checkDatabase, response);
    return;
  }
  checkBody(dataNode, context);
  if (checkDatabase) checkDatabaseBody(dataNode, context);
}

function checkCreateErrorOptions(
  call: CallExpression,
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  helpers: CreateErrorHelpers,
  steps: OptionWriteStep[] = [],
) {
  const inspected = inspectCreateErrorOptions(options, context, helpers);
  const initialState: CreateErrorState = {
    data: inspected.data,
    dataWritable: inspected.dataWritable,
    statuses: inspected.statuses,
    keyedOptions: inspected.keyedOptions,
  };
  const states = executeOptionSteps(steps, [initialState], context, helpers);
  if (!states) return;
  const publicOptionValues = new Set<Expression>(inspected.unkeyedOptions);
  for (const state of states) {
    for (const value of state.keyedOptions.values()) publicOptionValues.add(value);
  }
  for (const value of publicOptionValues) {
    const resolved = helpers.localConst(value, context);
    checkStackReads(resolved, context);
    if (resolved !== value) checkStackReads(value, context);
  }
  const checkedData = new Map<Expression, Set<boolean>>();
  for (const state of states) {
    if (!state.data) continue;
    const checkDatabase = isServerErrorState(call, state.statuses, context.checker, helpers);
    let seenFlags = checkedData.get(state.data);
    if (!seenFlags) {
      seenFlags = new Set<boolean>();
      checkedData.set(state.data, seenFlags);
    }
    if (seenFlags.has(checkDatabase)) continue;
    seenFlags.add(checkDatabase);
    checkCreateErrorData(state.data, checkDatabase, context, helpers);
  }
}

// `createError({ statusMessage, data })`: the stack anywhere, and a whole error or, unless the status
// is a literal 4xx, a database error only in `data`.
function checkCreateError(
  call: CallExpression,
  input: Expression | undefined,
  context: SecurityRuleContext,
  helpers: CreateErrorHelpers,
) {
  if (!input || underNonProductionGuard(call)) return;
  const stable = stableConstValue(input, context.checker);
  if (stable) {
    if (ts.isObjectLiteralExpression(stable)) return checkCreateErrorOptions(call, stable, context, helpers);
    if (!ts.isIdentifier(stable)) checkStackReads(stable, context);
    return;
  }
  const local = resolveLocalCreateErrorOptions(input, call, context);
  if (local) return checkCreateErrorOptions(call, local.options, context, helpers, local.steps);
  const node = helpers.localConst(input, context);
  if (!ts.isObjectLiteralExpression(node) && !ts.isIdentifier(node)) checkStackReads(node, context);
}

export { checkCreateError };
