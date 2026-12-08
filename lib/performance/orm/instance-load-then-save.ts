// orm-load-then-save: a Sequelize or Mongoose record loaded by key only to change a few scalar fields
// and `save()` it, which costs a read and a write where one UPDATE would do. Instance hooks, save
// middleware, custom validators, optimistic versioning and virtual fields make `save()` do more than
// the write, so any of them in the project keeps the rule quiet.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, propertyName } from '../schema/ts-helpers.js';
import { enclosingIteration } from '../site-fixes/helpers.js';
import { programSourceMatches } from './mongoose-patterns.js';
import { containerOf, isNumeric, isScalarValue, mentions, nullGuardOf, stepOf } from './typeorm-updates.js';
import type { CallExpression, Expression, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { UpdateStep } from '../types/typeorm-save-shape.js';

const RULE = 'orm-load-then-save';

interface OrmFlavor {
  readonly packages: readonly string[];
  readonly loads: ReadonlySet<string>;
  // Anything in the project that makes `save()` differ from a plain update.
  readonly saveExtras: RegExp;
  readonly virtualField: (field: string) => RegExp;
  // `counters` are `field: by` or `field: -by` entries.
  readonly rewrite: (model: string, sets: readonly string[], counters: readonly string[]) => string;
  // Mongoose update validators skip `$inc`, so a counter rewrite would drop min/max checks.
  readonly countersAllowed: boolean;
  readonly skipped: string;
}

const sequelize: OrmFlavor = {
  packages: ['sequelize', 'sequelize-typescript', '@sequelize/core'],
  loads: new Set(['findByPk', 'findOne']),
  saveExtras: /\b(?:before|after)(?:Save|Update|Upsert|Validate)\b|\baddHook\s*\(|\bhooks\s*:|\bversion\s*:\s*true/i,
  virtualField: (field) =>
    new RegExp(
      `\\b${field}\\s*:\\s*(?:\\{[^{}]*)?\\b(?:DataTypes|DataType|Sequelize)\\.VIRTUAL\\b|\\bVIRTUAL\\b[^;{}]*\\)\\s*(?:(?:declare|public|readonly)\\s+)*${field}\\b`,
    ),
  rewrite: (model, sets, counters) =>
    [
      sets.length ? `\`${model}.update({ ${sets.join(', ')} }, { where })\`` : '',
      counters.length ? `\`${model}.increment({ ${counters.join(', ')} }, { where })\`` : '',
    ]
      .filter(Boolean)
      .join(' and ') + ' writes without the read',
  skipped: 'Instance hooks such as beforeUpdate and beforeSave will not run.',
  countersAllowed: true,
};

const mongoose: OrmFlavor = {
  packages: ['mongoose'],
  loads: new Set(['findById', 'findOne']),
  saveExtras:
    /\.(?:pre|post)\(\s*(?:\[[^\]]*)?['"](?:save|validate)['"]|\bvalidate\s*:|\brequired\s*:\s*(?:function\b|\()|\boptimisticConcurrency\s*:\s*true/,
  virtualField: (field) => new RegExp(`\\.virtual\\(\\s*['"\`]${field}['"\`]`),
  rewrite: (model, sets) =>
    `\`${model}.updateOne(filter, { $set: { ${sets.join(', ')} } }, { runValidators: true })\` is one write`,
  skipped: 'save() middleware will not run.',
  countersAllowed: false,
};

const virtualPatterns = new Map<string, RegExp>();

function virtualPattern(flavor: OrmFlavor, field: string): RegExp {
  const key = flavor.packages[0] + ':' + field;
  const known = virtualPatterns.get(key);
  if (known) return known;
  const pattern = flavor.virtualField(field);
  virtualPatterns.set(key, pattern);
  return pattern;
}

interface RecordLoad {
  readonly flavor: OrmFlavor;
  readonly model: string;
  readonly statement: Statement;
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
  if (flavor) return { flavor, model: callee.expression.text, statement };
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
    else if (nullGuardOf(statement, record.text)) guards++;
    else return;
  }
}

// A plain stored field: declared as a property (not an accessor or method) and given a scalar.
function stepAllowed(step: UpdateStep, flavor: OrmFlavor, context: PerformanceRuleContext): boolean {
  const { checker } = context;
  const declaration = checker.getSymbolAtLocation(step.access.name)?.valueDeclaration;
  if (!declaration || !(ts.isPropertyDeclaration(declaration) || ts.isPropertySignature(declaration))) return false;
  if (programSourceMatches(context.program, virtualPattern(flavor, step.field))) return false;
  const value: Expression | undefined = step.value;
  if (step.kind === 'set') return value !== undefined && isScalarValue(checker.getTypeAtLocation(value));
  return isNumeric(checker.getTypeAtLocation(step.access)) && (!value || isNumeric(checker.getTypeAtLocation(value)));
}

// `field: by` for `+=`/`++` and `field: -by` for `-=`/`--`; undefined when one field moves both ways.
function counterEntries(steps: readonly UpdateStep[]): string[] | undefined {
  const directions = new Map<string, string>();
  for (const step of steps) {
    if (step.kind === 'set') continue;
    const amount = step.kind === 'decrement' ? '-by' : 'by';
    if ((directions.get(step.field) ?? amount) !== amount) return;
    directions.set(step.field, amount);
  }
  return [...directions].map(([field, amount]) => `${field}: ${amount}`);
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const shape = loadThenSave(call, context.checker);
  if (!shape?.steps.length || enclosingIteration(call)) return;
  const { flavor, steps } = shape;
  if (programSourceMatches(context.program, flavor.saveExtras)) return;
  if (!steps.every((step) => stepAllowed(step, flavor, context))) return;
  const fields = [...new Set(steps.map((step) => step.field))];
  const sets = [...new Set(steps.filter((step) => step.kind === 'set').map((step) => step.field))];
  const counters = counterEntries(steps);
  if (!counters || (counters.length && !flavor.countersAllowed)) return;
  const raceNote = counters.length ? ' The `+=` on a loaded value can also lose concurrent updates.' : '';
  context.report(
    shape.saveName,
    RULE,
    `This record is loaded only to change ${fields.join(', ')} and saved, which costs a read and a write; ${flavor.rewrite(shape.model, sets, counters)}. ${flavor.skipped}${raceNote}`,
  );
}

export { check };
