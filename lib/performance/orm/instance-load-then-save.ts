// orm-load-then-save: a Sequelize or Mongoose record loaded by key only to change a few scalar fields
// and `save()` it, which costs a read and a write where one UPDATE would do. Instance hooks, save
// middleware, custom validators, optimistic versioning and virtual fields make `save()` do more than
// the write, so any of them in the project keeps the rule quiet.
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage, decoratorsOf, packageOf, propertyName, resolvedSymbol } from '../schema/ts-helpers.js';
import { effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { enclosingIteration } from '../site-fixes/helpers.js';
import {
  changesOption,
  hasOpaqueSequelizeValidation,
  hasSinglePrimaryKey,
  isPlainMongooseAttribute,
  isScalarAttribute,
  mongooseDefinition,
  sequelizeDefinition,
  sequelizePackages,
} from './instance-save-model.js';
import { hasRuntimeModelOverrides } from './instance-save-overrides.js';
import { programSourceMatches } from './mongoose-patterns.js';
import { containerOf, isNumeric, isScalarValue, mentions, nullGuardOf, stepOf } from './typeorm-updates.js';
import type {
  CallExpression,
  Expression,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { UpdateStep } from '../types/typeorm-save-shape.js';

const RULE = 'orm-load-then-save';

interface OrmFlavor {
  readonly packages: readonly string[];
  readonly loads: ReadonlySet<string>;
  // Anything in the project that makes `save()` differ from a plain update.
  readonly saveExtras: RegExp;
  readonly skipped: string;
}

const sequelize: OrmFlavor = {
  packages: sequelizePackages,
  loads: new Set(['findByPk', 'findOne']),
  saveExtras:
    /\b(?:before|after)(?:Save|Update|BulkUpdate|Upsert|Validate|Find(?:AfterExpandIncludeAll|AfterOptions)?)\b|\b(?:addHook|addScope)(?:['"]\s*\])?\s*(?:\(|\.\s*(?:bind|call|apply)\s*\()|\bhooks['"]?\s*:|\bversion['"]?\s*:\s*(?:true\b|['"])/i,
  skipped: 'Instance hooks such as beforeUpdate and beforeSave will not run.',
};

const mongoose: OrmFlavor = {
  packages: ['mongoose'],
  loads: new Set(['findById', 'findOne']),
  saveExtras:
    /\.(?:pre|post)\s*\(\s*(?:\[[^\]]*?)?['"](?:init|save|validate|find(?:One)?|update(?:One|Many))['"]|\.path\s*\([^)]*\)\s*\.validate\s*\(|\bvalidate\s*:|\brequired\s*:\s*(?:function\b|\()|\boptimisticConcurrency['"]?\s*:\s*(?:true\b|\[)/,
  skipped: 'save() middleware will not run.',
};

interface RecordLoad {
  readonly flavor: OrmFlavor;
  readonly model: Expression;
  readonly argument: Expression;
  readonly method: string;
}

function onlyWhere(options: Expression): boolean {
  const value = ts.skipOuterExpressions(options);
  return (
    ts.isObjectLiteralExpression(value) &&
    value.properties.length === 1 &&
    (ts.isPropertyAssignment(value.properties[0]) || ts.isShorthandPropertyAssignment(value.properties[0])) &&
    propertyName(value.properties[0]) === 'where'
  );
}

// `const x = await Model.findByPk(id)` / `Model.findOne(filter)` / `Model.findById(id)`.
function loadOf(statement: Statement, name: string, checker: CheckerAdapter): RecordLoad | undefined {
  if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const)) return;
  const [declaration] = statement.declarationList.declarations;
  if (statement.declarationList.declarations.length !== 1 || declaration.type || !declaration.initializer) return;
  if (!ts.isIdentifier(declaration.name) || declaration.name.text !== name) return;
  const awaited = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isAwaitExpression(awaited)) return;
  const call = ts.skipOuterExpressions(awaited.expression);
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || !ts.isIdentifier(callee.expression)) return;
  const flavor = [sequelize, mongoose].find(
    (candidate) => candidate.loads.has(callee.name.text) && declaredInPackage(callee, checker, candidate.packages),
  );
  // A Sequelize findOne with options beyond `where` (a lock, a transaction) loads on purpose.
  if (flavor === sequelize && callee.name.text === 'findOne' && !onlyWhere(call.arguments[0])) return;
  if (flavor) return { flavor, model: callee.expression, argument: call.arguments[0], method: callee.name.text };
}

function isRecordGuard(statement: Statement, record: string): boolean {
  if (nullGuardOf(statement, record)) return true;
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  if (
    !ts.isBinaryExpression(condition) ||
    (condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsToken &&
      condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken)
  )
    return false;
  const left = ts.skipOuterExpressions(condition.left);
  const right = ts.skipOuterExpressions(condition.right);
  const identifier = left.kind === ts.SyntaxKind.NullKeyword ? right : left;
  const other = identifier === left ? right : left;
  if (!ts.isIdentifier(identifier) || identifier.text !== record || other.kind !== ts.SyntaxKind.NullKeyword)
    return false;
  const block = statement.thenStatement;
  const exit = ts.isBlock(block) && block.statements.length === 1 ? block.statements[0] : block;
  return ts.isThrowStatement(exit) || ts.isReturnStatement(exit);
}

// `const x = await Model.load(..); guards and field writes; await x.save();`, with `x` used nowhere
// else.
function loadThenSave(call: CallExpression, checker: CheckerAdapter) {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'save' || call.arguments.length) return;
  const record = callee.expression;
  const saveStatement = call.parent.parent;
  if (!ts.isIdentifier(record) || !ts.isAwaitExpression(call.parent) || !ts.isExpressionStatement(saveStatement)) {
    return;
  }
  if (!ts.isBlock(saveStatement.parent)) return;
  const statements = saveStatement.parent.statements;
  const steps: UpdateStep[] = [];
  let guards = 0;
  let guardedBeforeFirstWrite = false;
  for (let index = statements.indexOf(saveStatement) - 1; index >= 0; index--) {
    const statement = statements[index];
    const load = loadOf(statement, record.text, checker);
    if (load) {
      const used = steps.length + guards + 2;
      if ((guards > 0 && !guardedBeforeFirstWrite) || mentions(containerOf(statement), record.text) !== used) return;
      return { ...load, record: record.text, recordNode: record, steps: steps.reverse(), saveName: callee.name };
    }
    const step = stepOf(statement, record.text);
    if (mentions(statement, record.text) !== 1) return;
    if (step) {
      steps.push(step);
      guardedBeforeFirstWrite = false;
    } else if (isRecordGuard(statement, record.text)) {
      guards++;
      guardedBeforeFirstWrite = true;
    } else return;
  }
}

// A value that Mongoose can omit from an update must not be rendered as a $set.
function mayHaveType(type: TypeAdapter, flags: number): boolean {
  if (type.isUnion()) return type.types?.some((member) => mayHaveType(member, flags)) ?? true;
  return Boolean(type.flags & flags);
}

function stepAllowed(
  step: UpdateStep,
  flavor: OrmFlavor,
  attributes: ObjectLiteralExpression,
  virtuals: ReadonlySet<string> | undefined,
  context: PerformanceRuleContext,
): boolean {
  const { checker } = context;
  const declarations = resolvedSymbol(step.access.name, checker)?.declarations ?? [];
  if (
    flavor === sequelize &&
    declarations.some(
      (declaration) =>
        ts.isPropertyDeclaration(declaration) &&
        !(ts.getCombinedModifierFlags(declaration) & (ts.ModifierFlags.Ambient | ts.ModifierFlags.Abstract)),
    )
  )
    return false;
  const typed = declarations.some(
    (declaration) => ts.isPropertyDeclaration(declaration) || ts.isPropertySignature(declaration),
  );
  const counter = step.kind !== 'set';
  const property = effectiveProperty(attributes, step.field);
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return false;
  const attribute = unwrapExpression(property.initializer);
  if (attribute && ts.isObjectLiteralExpression(attribute)) {
    if (['get', 'set', 'validate'].some((key) => effectiveProperty(attribute, key))) return false;
  }
  const editAllowed =
    flavor === mongoose
      ? typed && !counter && !virtuals?.has(step.field) && mongooseFieldAllowed(attribute, checker)
      : sequelizeFieldAllowed(attribute, step, checker) &&
        declarations.every(
          (declaration) =>
            !ts.isGetAccessorDeclaration(declaration) &&
            !ts.isSetAccessorDeclaration(declaration) &&
            !decoratorsOf(declaration).length,
        );
  if (!editAllowed || (counter && typed && !isNumeric(checker.getTypeAtLocation(step.access)))) return false;
  const value = step.value && checker.getTypeAtLocation(step.value);
  if (counter) return !value || isNumeric(value);
  const prohibitUndefined =
    flavor === mongoose ||
    (attribute &&
      ts.isObjectLiteralExpression(attribute) &&
      effectiveProperty(attribute, 'allowNull') !== 'unknown' &&
      changesOption(attribute, 'allowNull', ts.SyntaxKind.TrueKeyword));
  return Boolean(
    value &&
    isScalarValue(value) &&
    (!prohibitUndefined || !mayHaveType(value, ts.TypeFlags.Undefined | ts.TypeFlags.Void)),
  );
}

function mongooseFieldAllowed(attribute: Expression, checker: CheckerAdapter): boolean {
  return (
    isPlainMongooseAttribute(attribute, checker) &&
    (!ts.isObjectLiteralExpression(attribute) || !changesOption(attribute, 'required', ts.SyntaxKind.FalseKeyword))
  );
}

function isPrimaryKeyAttribute(attribute: Expression): boolean {
  if (!ts.isObjectLiteralExpression(attribute)) return false;
  const primaryKey = effectiveProperty(attribute, 'primaryKey');
  if (!primaryKey) return false;
  return (
    primaryKey === 'unknown' ||
    !ts.isPropertyAssignment(primaryKey) ||
    unwrapExpression(primaryKey.initializer)?.kind !== ts.SyntaxKind.FalseKeyword
  );
}

function sequelizeFieldAllowed(attribute: Expression, step: UpdateStep, checker: CheckerAdapter): boolean {
  const counter = step.kind !== 'set';
  if (isPrimaryKeyAttribute(attribute) || !isScalarAttribute(attribute, counter, checker)) return false;
  if (!counter) return true;
  const nullable = ts.isObjectLiteralExpression(attribute) ? effectiveProperty(attribute, 'allowNull') : undefined;
  return (
    !!nullable &&
    nullable !== 'unknown' &&
    ts.isPropertyAssignment(nullable) &&
    unwrapExpression(nullable.initializer).kind === ts.SyntaxKind.FalseKeyword
  );
}

function parameterIsStable(parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const name = parameter.name;
  if (!ts.isIdentifier(name)) return false;
  const symbol = resolvedSymbol(name, checker);
  if (!symbol) return false;
  const writes = (node: Node): true | undefined => {
    if (ts.isIdentifier(node) && node !== name && node.text === name.text && ts.isAssignmentTarget(node)) {
      const target = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : resolvedSymbol(node, checker);
      if (target === symbol) return true;
    }
    return ts.forEachChild(node, writes);
  };
  return !writes(parameter.parent);
}

// Keep snippets on one line and omit literals other than ordinary unit counter steps.
function displayValue(expression: Expression, checker: CheckerAdapter, numeric = false): string | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(value)) {
    const declaration = resolvedSymbol(value, checker)?.valueDeclaration;
    if (
      declaration &&
      ((ts.isParameter(declaration) && parameterIsStable(declaration, checker)) ||
        (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration)))
    )
      return value.text;
  }
  if (numeric && ts.isNumericLiteral(value) && value.text === '1') return value.text;
}

function updateEntries(steps: readonly UpdateStep[], checker: CheckerAdapter) {
  const fields = new Set<string>();
  const sets: string[] = [];
  const counters: string[] = [];
  let exactValues = true;
  for (const step of steps) {
    if (fields.has(step.field)) return;
    fields.add(step.field);
    const counter = step.kind !== 'set';
    const value = step.value ? displayValue(step.value, checker, counter) : '1';
    if (!value) exactValues = false;
    if (step.kind === 'set') {
      sets.push(!value || value === step.field ? step.field : `${step.field}: ${value}`);
    } else {
      const signed = step.kind === 'decrement' ? (value === '1' ? '-1' : `-(${value})`) : value;
      counters.push(value ? `${step.field}: ${signed}` : step.field);
    }
  }
  return { sets, counters, exactValues };
}

function reusableKey(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.every(reusableKey) ?? false;
  const primitive =
    ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike | ts.TypeFlags.BooleanLike;
  return Boolean(type.flags & primitive);
}

const writeConditions =
  'Use a changed-value predicate only when no-op behavior may be decided at write time. Retain the lookup and save when a no-op must preserve concurrent changes after the row was loaded';

const preserveFinderPredicates =
  'If replacing the save, scope the write to the complete primary key of the selected row and retain its original finder predicates, including authorization conditions.';

function rewrite(
  load: RecordLoad & { record: string },
  entries: NonNullable<ReturnType<typeof updateEntries>>,
  checker: CheckerAdapter,
  singlePrimaryKey: boolean,
  timestampsDisabled: boolean,
): string | undefined {
  const model = load.model.getText();
  const input = reusableKey(checker.getTypeAtLocation(load.argument))
    ? displayValue(load.argument, checker)
    : undefined;
  const { sets, exactValues } = entries;
  if (load.flavor === mongoose) {
    if (!timestampsDisabled)
      return 'retain the lookup and save to preserve the timestamp behavior of unchanged and concurrently modified documents';
    const missingRow =
      'Check matchedCount when the document is missing. Retain the lookup and save if a no-op must preserve a concurrent change from the loaded value. ' +
      writeConditions;
    if (load.method === 'findOne') return 'retain the lookup and save. ' + preserveFinderPredicates;
    const keepLookup = !input || !exactValues;
    const id = keepLookup ? `${load.record}._id` : input;
    if (!exactValues)
      return `retain the lookup and use updateOne scoped to ${id} with the existing assignment values and runValidators enabled. ${missingRow}`;
    const update = `\`${model}.updateOne({ _id: ${id} }, { $set: { ${sets.join(', ')} } }, { runValidators: true })\``;
    return keepLookup
      ? `keep the lookup and target its document with ${update}. ${missingRow}`
      : `${update} is one write. ${missingRow}`;
  }

  return sequelizeRewrite(load.method, entries, model, input, { singlePrimaryKey, timestampsDisabled });
}

function sequelizeRewrite(
  method: RecordLoad['method'],
  { sets, counters, exactValues }: NonNullable<ReturnType<typeof updateEntries>>,
  model: string,
  input: string | undefined,
  { singlePrimaryKey, timestampsDisabled }: { singlePrimaryKey: boolean; timestampsDisabled: boolean },
): string {
  if (method === 'findOne') return 'retain the lookup and save. ' + preserveFinderPredicates;
  if (!input || !singlePrimaryKey) {
    return 'retain the lookup and scope any replacement write to the primary key of the selected row. Use its complete primary key';
  }
  const missingRow = 'Check missing rows using a reliable matched-row count';
  if (!exactValues) {
    return (
      'review a single primary-key write using the existing values and preserving their evaluation order. ' + missingRow
    );
  }
  const where = `{ where: { [${model}.primaryKeyAttribute]: ${input} } }`;
  if (!timestampsDisabled)
    return (
      'consider a write using ' +
      where +
      '. To preserve load-time timestamp behavior, retain the lookup and save. ' +
      missingRow +
      (sets.length ? '. ' + writeConditions : '')
    );
  if (counters.length) return sequelizeCounterAdvice(sets, counters, model, where) + ' ' + missingRow;
  const guardedWhere = `{ where: { [Op.and]: [{ [${model}.primaryKeyAttribute]: ${input} }, changedValuePredicate] } }`;
  return `\`${model}.update({ ${sets.join(', ')} }, ${guardedWhere})\` writes without the read when you import Op and supply a changed-value predicate. Zero matched rows can mean either missing or unchanged. Retain the lookup and save when you must distinguish these cases. ${writeConditions}`;
}

function sequelizeCounterAdvice(sets: string[], counters: string[], model: string, where: string): string {
  if (sets.length) {
    return `review one database update with the assignments { ${sets.join(', ')} } and signed adjustments { ${counters.join(', ')} } using ${where}. Apply adjustments independently of the assignment comparison. Retain the lookup and save when an unchanged assignment must preserve concurrent changes.`;
  }
  return `\`${model}.increment({ ${counters.join(', ')} }, ${where})\` writes without the read.`;
}

type SaveShape = NonNullable<ReturnType<typeof loadThenSave>>;

function supportedSequelizeWrite(shape: SaveShape, context: PerformanceRuleContext) {
  const { model, steps, flavor } = shape;
  const { checker } = context;
  const definition = sequelizeDefinition(model, checker);
  if (!definition) return;
  const { attributes, options } = definition;
  if (
    changesOption(options, 'version', ts.SyntaxKind.FalseKeyword) ||
    changesOption(options, 'paranoid', ts.SyntaxKind.FalseKeyword)
  )
    return;
  if (
    options &&
    ts.isObjectLiteralExpression(options) &&
    ['validate', 'defaultScope', 'hooks', 'getterMethods', 'setterMethods'].some((key) =>
      effectiveProperty(options, key),
    )
  )
    return;
  const validate = checker.getTypeAtLocation(shape.recordNode).getProperty('validate');
  if (validate?.declarations?.some((declaration) => !sequelizePackages.includes(packageOf(declaration) ?? ''))) return;
  const timestamps =
    options && ts.isObjectLiteralExpression(options) ? effectiveProperty(options, 'timestamps') : undefined;
  const timestampsDisabled =
    !!timestamps &&
    timestamps !== 'unknown' &&
    ts.isPropertyAssignment(timestamps) &&
    unwrapExpression(timestamps.initializer)?.kind === ts.SyntaxKind.FalseKeyword;
  const singlePrimaryKey = hasSinglePrimaryKey(attributes, checker);
  if (
    hasOpaqueSequelizeValidation(attributes, checker) ||
    !steps.every((step) => stepAllowed(step, flavor, attributes, undefined, context))
  )
    return;
  return { singlePrimaryKey, timestampsDisabled };
}

function supportedMongooseWrite(shape: SaveShape, context: PerformanceRuleContext) {
  const { model, steps, flavor } = shape;
  const definition = mongooseDefinition(model, context.checker, context.program);
  if (
    !definition ||
    !steps.every(
      (step) => step.field !== '_id' && stepAllowed(step, flavor, definition.fields, definition.virtuals, context),
    )
  )
    return;
  return { singlePrimaryKey: false, timestampsDisabled: !definition.timestampsEnabled };
}
function check(call: CallExpression, context: PerformanceRuleContext): void {
  const shape = loadThenSave(call, context.checker);
  if (!shape?.steps.length || enclosingIteration(call)) return;
  const { flavor, model, steps } = shape;
  if (!declaredInPackage(call.expression, context.checker, flavor.packages)) return;
  if (programSourceMatches(context.program, flavor.saveExtras)) return;
  const { checker, program } = context;
  const staticWrites =
    flavor === mongoose
      ? ['updateOne']
      : [...new Set(steps.map((step) => (step.kind === 'set' ? 'update' : 'increment')))];
  const involvedMethods = new Set([shape.method, ...staticWrites]);
  if (shape.method === 'findByPk' || shape.method === 'findById') involvedMethods.add('findOne');
  if (flavor === sequelize) involvedMethods.add('findAll');
  const modelType = checker.getTypeAtLocation(model);
  if (
    [...involvedMethods].some((method) =>
      modelType
        .getProperty(method)
        ?.declarations?.some((declaration) => !flavor.packages.includes(packageOf(declaration) ?? '')),
    )
  )
    return;
  if (hasRuntimeModelOverrides(model, checker, program, flavor.packages, involvedMethods)) return;
  const storage =
    flavor === sequelize ? supportedSequelizeWrite(shape, context) : supportedMongooseWrite(shape, context);
  if (!storage) return;
  const { singlePrimaryKey, timestampsDisabled } = storage;
  const entries = updateEntries(steps, checker);
  const replacement = entries && rewrite(shape, entries, checker, singlePrimaryKey, timestampsDisabled);
  if (!replacement) return;
  const fields = [...new Set(steps.map((step) => step.field))];
  const raceNote = entries?.counters.length
    ? ' The counter change on a loaded value can lose concurrent updates. Replaying a direct increment can apply it again after an ambiguous failure. Use an idempotent operation or keep the original save when retries reuse the loaded instance.'
    : '';
  context.report(
    shape.saveName,
    RULE,
    `This record is loaded only to change ${fields.join(', ')} and saved, which costs a read and a write; ${replacement}. ${flavor.skipped} Preserve no-op saves and timestamps for unchanged values.${raceNote}`,
  );
}

export { check };
