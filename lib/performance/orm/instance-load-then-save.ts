// orm-load-then-save: a Sequelize or Mongoose record loaded by key only to change a few scalar fields
// and `save()` it, which costs a read and a write where one UPDATE would do. Instance hooks, save
// middleware, custom validators, optimistic versioning and virtual fields make `save()` do more than
// the write, so any of them in the project keeps the rule quiet.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, decoratorsOf, propertyName, resolvedSymbol } from '../schema/ts-helpers.js';
import { effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { escapeRegExp } from '../../shared/system/text-helpers.js';
import { enclosingIteration } from '../site-fixes/helpers.js';
import {
  isScalarAttribute,
  isVirtualAttribute,
  mongooseVirtuals,
  sequelizeAttributes,
  sequelizePackages,
} from './instance-save-model.js';
import { programSourceMatches } from './mongoose-patterns.js';
import { containerOf, isNumeric, isScalarValue, mentions, nullGuardOf, stepOf } from './typeorm-updates.js';
import type { CallExpression, Expression, ObjectLiteralExpression, Statement } from 'typescript';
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
    /\b(?:before|after)(?:Save|Update|BulkUpdate|Upsert|Validate|Find(?:AfterExpandIncludeAll|AfterOptions)?)\b|\baddHook\s*\(|\bhooks\s*:|\bversion['"]?\s*:\s*(?:true\b|['"])/i,
  skipped: 'Instance hooks such as beforeUpdate and beforeSave will not run.',
};

const mongoose: OrmFlavor = {
  packages: ['mongoose'],
  loads: new Set(['findById', 'findOne']),
  saveExtras:
    /\.(?:pre|post)\s*\(\s*(?:\[[^\]]*?)?['"](?:save|validate|find(?:One)?|update(?:One|Many))['"]|\.path\s*\([^)]*\)\s*\.validate\s*\(|\bvalidate\s*:|\brequired\s*:\s*(?:function\b|\()|\boptimisticConcurrency['"]?\s*:\s*(?:true\b|\[)/,
  skipped: 'save() middleware will not run.',
};

const virtualPatterns = new Map<string, RegExp>();

function virtualPattern(field: string): RegExp {
  let pattern = virtualPatterns.get(field);
  if (!pattern) {
    pattern = new RegExp(`\\.\\s*virtual\\(\\s*['"\\x60]${escapeRegExp(field)}['"\\x60]`);
    virtualPatterns.set(field, pattern);
  }
  return pattern;
}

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
  if (!ts.isBinaryExpression(condition) || condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsToken)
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
  for (let index = statements.indexOf(saveStatement) - 1; index >= 0; index--) {
    const statement = statements[index];
    const load = loadOf(statement, record.text, checker);
    if (load) {
      const used = steps.length + guards + 2;
      if (mentions(containerOf(statement), record.text) !== used) return;
      return { ...load, steps: steps.reverse(), saveName: callee.name };
    }
    const step = stepOf(statement, record.text);
    if (mentions(statement, record.text) !== 1) return;
    if (step) steps.push(step);
    else if (isRecordGuard(statement, record.text)) guards++;
    else return;
  }
}

// A value that Mongoose can omit from an update must not be rendered as a $set.
function mayBeUndefined(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.some(mayBeUndefined) ?? true;
  return Boolean(type.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Void));
}

function stepAllowed(
  step: UpdateStep,
  flavor: OrmFlavor,
  attributes: ObjectLiteralExpression | undefined,
  virtuals: ReadonlySet<string> | undefined,
  context: PerformanceRuleContext,
): boolean {
  const { checker } = context;
  const declaration = resolvedSymbol(step.access.name, checker)?.valueDeclaration;
  const typed = declaration && (ts.isPropertyDeclaration(declaration) || ts.isPropertySignature(declaration));
  const counter = step.kind !== 'set';
  if (flavor === mongoose) {
    if (!typed || counter) return false;
    if (virtuals?.has(step.field) ?? programSourceMatches(context.program, virtualPattern(step.field))) return false;
  } else {
    const property = attributes && effectiveProperty(attributes, step.field);
    if (property && (property === 'unknown' || !ts.isPropertyAssignment(property))) return false;
    const attribute = property && unwrapExpression(property.initializer);
    if (!typed && !isScalarAttribute(attribute, counter, checker)) return false;
    if (
      isVirtualAttribute(attribute, checker) ||
      (typed && decoratorsOf(declaration).some((decorator) => /\b(?:VIRTUAL|Virtual)\b/.test(decorator.getText())))
    )
      return false;
    if (attribute && ts.isObjectLiteralExpression(attribute)) {
      if (effectiveProperty(attribute, 'set') || effectiveProperty(attribute, 'get')) return false;
      if (counter && effectiveProperty(attribute, 'validate')) return false;
    }
    if (counter && typed && !isNumeric(checker.getTypeAtLocation(step.access))) return false;
  }
  const value = step.value && checker.getTypeAtLocation(step.value);
  if (counter) return !value || isNumeric(value);
  return Boolean(value && isScalarValue(value) && (flavor !== mongoose || !mayBeUndefined(value)));
}

function updateEntries(steps: readonly UpdateStep[]) {
  const assignments = new Map<string, string>();
  const adjustments = new Map<string, { kind: UpdateStep['kind']; amounts: string[] }>();
  for (const step of steps) {
    if (assignments.has(step.field)) return;
    const previous = adjustments.get(step.field);
    if (step.kind === 'set' && step.value) {
      if (previous) return;
      const value = step.value.getText();
      assignments.set(step.field, value === step.field ? value : `${step.field}: ${value}`);
    } else {
      if (previous && previous.kind !== step.kind) return;
      const amount = step.value?.getText() ?? '1';
      const adjustment = previous ?? { kind: step.kind, amounts: [] };
      adjustment.amounts.push(amount);
      adjustments.set(step.field, adjustment);
    }
  }
  const counters = [...adjustments].map(([field, adjustment]) => {
    const amount =
      adjustment.amounts.length === 1
        ? adjustment.amounts[0]
        : adjustment.amounts.map((value) => `(${value})`).join(' + ');
    return `${field}: ${adjustment.kind === 'decrement' ? (amount === '1' ? '-1' : `-(${amount})`) : amount}`;
  });
  return { sets: [...assignments.values()], counters };
}

function rewrite(
  load: RecordLoad,
  entries: NonNullable<ReturnType<typeof updateEntries>>,
  checker: CheckerAdapter,
): string | undefined {
  const model = load.model.getText();
  const input = load.argument.getText();
  const { sets, counters } = entries;
  if (load.flavor === mongoose) {
    const filter = load.method === 'findById' ? `{ _id: ${input} }` : input;
    return `\`${model}.updateOne(${filter}, { $set: { ${sets.join(', ')} } }, { runValidators: true })\` is one write`;
  }

  if (load.method === 'findOne') {
    return `keep the lookup \`${model}.findOne(${input})\` unless its filter identifies one row by primary key. Scope any replacement write to the primary key of the selected row`;
  }
  if (!isScalarValue(checker.getTypeAtLocation(load.argument))) return;
  const where = `{ where: { [${model}.primaryKeyAttribute]: ${input} } }`;
  const update = sets.length ? `\`${model}.update({ ${sets.join(', ')} }, ${where})\`` : undefined;
  const increment = counters.length ? `\`${model}.increment({ ${counters.join(', ')} }, ${where})\`` : undefined;
  if (update && increment)
    return `${update} and ${increment} must run in the same transaction to keep these changes atomic`;
  return `${update ?? increment} writes without the read`;
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const shape = loadThenSave(call, context.checker);
  if (!shape?.steps.length || enclosingIteration(call)) return;
  const { flavor, model, steps } = shape;
  if (programSourceMatches(context.program, flavor.saveExtras)) return;
  const attributes = flavor === sequelize ? sequelizeAttributes(model, context.checker) : undefined;
  const virtuals = flavor === mongoose ? mongooseVirtuals(model, context.checker, context.program) : undefined;
  if (!steps.every((step) => stepAllowed(step, flavor, attributes, virtuals, context))) return;
  const entries = updateEntries(steps);
  const replacement = entries && rewrite(shape, entries, context.checker);
  if (!replacement) return;
  const fields = [...new Set(steps.map((step) => step.field))];
  const raceNote = entries?.counters.length
    ? ' The counter change on a loaded value can also lose concurrent updates.'
    : '';
  context.report(
    shape.saveName,
    RULE,
    `This record is loaded only to change ${fields.join(', ')} and saved, which costs a read and a write; ${replacement}. ${flavor.skipped}${raceNote}`,
  );
}

export { check };
