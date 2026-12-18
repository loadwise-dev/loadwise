// Recognises a query call (or a builder chain ending in one) that returns a list of rows, and the limit
// it was given: a small literal bounds the list, a page size leaves it unknown, no limit makes it large.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { isDrizzleRelationalList } from '../orm/drizzle.js';
import { prismaModelName } from '../orm/prisma.js';
import { rowSource } from '../orm/row-sources.js';
import { bounded, large, smallLiteralValue } from './collection-trace.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { Traced } from './collection-trace.js';

// Where a list method takes its row limit: the options argument and the option names it reads there.
interface LimitOptions {
  argument: number;
  names: ReadonlySet<string>;
}

interface OrmListCall {
  label: string;
  // Undefined when the method takes no limit option, such as TypeORM `findBy(where)` or `getMany()`.
  limitOptions?: LimitOptions;
  // Libraries Loadwise only recognises by row source; their limit can sit in any argument.
  anyArgument?: boolean;
}

const genericLimitNames = new Set(['take', 'limit', 'first', 'top']);
const limitChainSteps = new Set(['limit', 'take']);
// Calls on the returned promise transform the rows already fetched; a later `.limit()` is unrelated.
const promiseSteps = new Set(['then', 'catch', 'finally']);
const typeormOptionMethods = new Set(['find', 'findAndCount']);
const typeormListMethods = new Set([...typeormOptionMethods, 'findBy', 'findAndCountBy', 'getMany', 'getRawMany']);
const sequelizeListMethods = new Set(['findAll', 'findAndCountAll']);
const MAX_OPTION_ALIAS_HOPS = 3;
const UNKNOWN_TYPE_FLAGS = ts.TypeFlags.Any | ts.TypeFlags.Unknown;

const optionsIn = (names: readonly string[]): LimitOptions => ({ argument: 0, names: new Set(names) });

// The initializer of a local const that `expression` names, so `const options = { take: 5 }` is read through.
function constInitializer(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isIdentifier(expression)) return;
  const declaration = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  return declaration.initializer;
}

// Whether a value Loadwise cannot read may still carry one of the limit options, judged by its type.
function mayCarryLimit(expression: Expression, names: ReadonlySet<string>, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(expression);
  if (hasBitFlag(type.flags, UNKNOWN_TYPE_FLAGS) || type.isUnion()) return true;
  return [...names].some((name) => type.getProperty(name) !== undefined);
}

function limitValue(name: string, value: Expression, checker: CheckerAdapter, hops = 0): Traced {
  const resolved = hops < MAX_OPTION_ALIAS_HOPS ? constInitializer(ts.skipOuterExpressions(value), checker) : undefined;
  if (resolved) return limitValue(name, resolved, checker, hops + 1);
  const size = smallLiteralValue(value);
  return size === undefined
    ? { size: 'unknown', reason: `${name}: page size` }
    : bounded(`${name}: small literal`, size);
}

const UNREADABLE_LIMIT: Traced = { size: 'unknown', reason: 'options may set a limit' };

// The limit an options value ends up with under JavaScript property order: a later property or spread
// overrides an earlier one. Undefined when no limit is set; unknown when a spread or value may set one.
function effectiveLimit(
  options: Expression,
  names: ReadonlySet<string>,
  checker: CheckerAdapter,
  hops = 0,
): Traced | undefined {
  const value = ts.skipOuterExpressions(options);
  const aliased = hops < MAX_OPTION_ALIAS_HOPS ? constInitializer(value, checker) : undefined;
  if (aliased) return effectiveLimit(aliased, names, checker, hops + 1);
  if (!ts.isObjectLiteralExpression(value)) return mayCarryLimit(value, names, checker) ? UNREADABLE_LIMIT : undefined;
  let limit: Traced | undefined;
  for (const property of value.properties) {
    if (ts.isSpreadAssignment(property)) {
      limit = effectiveLimit(property.expression, names, checker, hops + 1) ?? limit;
      continue;
    }
    const name = property.name && ts.isIdentifier(property.name) ? property.name.text : undefined;
    if (!name || !names.has(name)) continue;
    if (ts.isPropertyAssignment(property)) limit = limitValue(name, property.initializer, checker);
    else if (ts.isShorthandPropertyAssignment(property)) limit = limitValue(name, property.name, checker);
    else limit = UNREADABLE_LIMIT;
  }
  return limit;
}

// `.take(5)` or `.limit(5)` on the builder chain: before the list call (`qb.take(5).getMany()`) or after
// it on a builder that runs later (`db.select().from(users).limit(5)`), but never across a promise step.
function chainLimit(call: CallExpression): Traced | undefined {
  const stepLimit = (step: string, stepCall: CallExpression): Traced => {
    const size = smallLiteralValue(stepCall.arguments[0]);
    return size === undefined
      ? { size: 'unknown', reason: `.${step}() page size` }
      : bounded(`.${step}() small literal`, size);
  };
  for (const inner of chainCalls(call).slice(1)) {
    const callee = inner.expression;
    if (ts.isPropertyAccessExpression(callee) && limitChainSteps.has(callee.name.text))
      return stepLimit(callee.name.text, inner);
  }
  let top: Node = call;
  while (ts.isPropertyAccessExpression(top.parent) && ts.isCallExpression(top.parent.parent)) {
    const step = top.parent.name.text;
    if (promiseSteps.has(step)) return;
    const stepCall = top.parent.parent;
    if (limitChainSteps.has(step)) return stepLimit(step, stepCall);
    top = stepCall;
  }
}

// The limit an ORM list call was given: bounded for a small literal, unknown for a page size or an
// option Loadwise cannot read, undefined when nothing limits it.
function limitOf(call: CallExpression, list: OrmListCall, checker: CheckerAdapter): Traced | undefined {
  const { limitOptions } = list;
  if (list.anyArgument) {
    for (const argument of call.arguments) {
      const options = ts.skipOuterExpressions(argument);
      if (!ts.isObjectLiteralExpression(options)) continue;
      const limit = effectiveLimit(options, genericLimitNames, checker);
      if (limit) return limit;
    }
  } else if (limitOptions) {
    const options = call.arguments[limitOptions.argument];
    const limit = options && effectiveLimit(options, limitOptions.names, checker);
    if (limit) return limit;
  }
  return chainLimit(call);
}

// One query call recognised by the existing ORM recognisers as returning a list of rows.
function ormListCall(call: CallExpression, context: PerformanceRuleContext): OrmListCall | undefined {
  const access = call.expression;
  if (ts.isPropertyAccessExpression(access)) {
    const method = access.name.text;
    if (method === 'findMany' && prismaModelName(access.name, context.checker))
      return { label: 'Prisma findMany()', limitOptions: optionsIn(['take']) };
    if (isDrizzleRelationalList(access.name, context.checker))
      return { label: 'Drizzle findMany()', limitOptions: optionsIn(['limit']) };
    if (typeormListMethods.has(method) && declaredInPackage(access, context.checker, ['typeorm']))
      return {
        label: `TypeORM ${method}()`,
        limitOptions: typeormOptionMethods.has(method) ? optionsIn(['take']) : undefined,
      };
    if (
      sequelizeListMethods.has(method) &&
      declaredInPackage(access, context.checker, ['sequelize', 'sequelize-typescript'])
    )
      return { label: `Sequelize ${method}()`, limitOptions: optionsIn(['limit']) };
  }
  const source = rowSource(call, context, false);
  if (source) return { label: `${source.library} query`, anyArgument: true };
}

// The calls of a builder chain from the outermost step inwards, such as `.where()`, `.from()`, `.select()`.
function chainCalls(call: CallExpression): CallExpression[] {
  const calls: CallExpression[] = [];
  let current: Expression = call;
  while (ts.isCallExpression(current)) {
    calls.push(current);
    const callee = current.expression;
    if (!ts.isPropertyAccessExpression(callee)) break;
    current = ts.skipOuterExpressions(callee.expression);
  }
  return calls;
}

function ormList(call: CallExpression, context: PerformanceRuleContext): Traced | undefined {
  for (const step of chainCalls(call)) {
    const list = ormListCall(step, context);
    if (!list) continue;
    return limitOf(step, list, context.checker) ?? large(`${list.label} result`, 'database');
  }
}

export { ormList };
