// Libraries that build a `pg` pool from their own options for `pool-without-connection-timeout`: a TypeORM postgres
// data source and Drizzle's node-postgres driver given a connection string. Both pass no `connectionTimeoutMillis`
// unless the caller sets one, so the pool keeps pg's default of 0 and waits for a connection forever.
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { findingAt } from './source-helpers.js';
import { declaredIn } from './resource-leak-sessions.js';
import { effectiveProperty, isEffectivelySet, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, NewExpression, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

const pgTimeout = 'connectionTimeoutMillis';

function literalOptions(argument: Expression | undefined): ObjectLiteralExpression | undefined {
  const options = argument && unwrapExpression(argument);
  return options && ts.isObjectLiteralExpression(options) ? options : undefined;
}

// Raw pg options lack the timeout only when they are visible and do not set it.
function pgOptionsLackTimeout(options: Expression, checker: CheckerAdapter): boolean {
  const literal = literalOptions(options);
  return literal !== undefined && isEffectivelySet(literal, pgTimeout, checker) === false;
}

// `new DataSource({ type: 'postgres', ... })`: TypeORM maps `connectTimeoutMS` to the pool's timeout and merges
// `extra` over it, so either can set it.
function typeormLacksTimeout(creation: NewExpression, checker: CheckerAdapter): boolean {
  const options = literalOptions(creation.arguments?.[0]);
  if (!options || !declaredIn(creation, checker, ['typeorm'])) return false;
  const type = effectiveProperty(options, 'type');
  if (!type || type === 'unknown' || !ts.isPropertyAssignment(type)) return false;
  const kind = unwrapExpression(type.initializer);
  if (!ts.isStringLiteralLike(kind) || kind.text !== 'postgres') return false;
  // `extra` is merged last, so a `connectionTimeoutMillis` written there wins over `connectTimeoutMS`.
  const extra = effectiveProperty(options, 'extra');
  if (extra === 'unknown' || (extra && !ts.isPropertyAssignment(extra))) return false;
  const extraOptions = extra && literalOptions(extra.initializer);
  if (extra && !extraOptions) return false;
  if (extraOptions && effectiveProperty(extraOptions, pgTimeout) !== undefined)
    return isEffectivelySet(extraOptions, pgTimeout, checker) === false;
  return isEffectivelySet(options, 'connectTimeoutMS', checker) === false;
}

// `drizzle(url)` and `drizzle({ connection })` from drizzle-orm/node-postgres create the pool themselves; given a
// `client` they reuse it, and a pool the caller built is checked where it is constructed.
function drizzleLacksTimeout(creation: CallExpression, checker: CheckerAdapter): boolean {
  const [config] = creation.arguments;
  if (!config || !declaredIn(creation, checker, ['drizzle-orm/node-postgres'])) return false;
  const value = unwrapExpression(config);
  const options = literalOptions(value);
  if (!options) return Boolean(checker.getTypeAtLocation(value).flags & ts.TypeFlags.StringLike);
  const connection = effectiveProperty(options, 'connection');
  if (!connection || connection === 'unknown') return false;
  if (!ts.isPropertyAssignment(connection) && !ts.isShorthandPropertyAssignment(connection)) return false;
  if (effectiveProperty(options, 'client') !== undefined) return false;
  const target = ts.isPropertyAssignment(connection) ? unwrapExpression(connection.initializer) : connection.name;
  if (checker.getTypeAtLocation(target).flags & ts.TypeFlags.StringLike) return true;
  return pgOptionsLackTimeout(target, checker);
}

const typeormMessage =
  'This TypeORM postgres data source sets no connectTimeoutMS, so its pg pool keeps the default of 0 and waits forever for a connection. Choose a timeout that fits the caller’s connection acquisition budget.';
const drizzleMessage =
  'This drizzle() call builds a pg pool without connectionTimeoutMillis, whose default of 0 waits forever. Pass `connection` options with a timeout, or a pool configured with one.';

function checkWrappedPoolTimeouts(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const typeorm = /['"]typeorm['"]|\bDataSource\b/.test(sourceFile.text);
  const drizzle = /['"]drizzle-orm\/node-postgres['"]|\bdrizzle\b/.test(sourceFile.text);
  if (!typeorm && !drizzle) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    const message =
      typeorm && ts.isNewExpression(node) && typeormLacksTimeout(node, checker)
        ? typeormMessage
        : drizzle && ts.isCallExpression(node) && drizzleLacksTimeout(node, checker)
          ? drizzleMessage
          : undefined;
    if (message) findings.push(findingAt(sourceFile, file, node, 'pool-without-connection-timeout', message));
  });
  return findings;
}

export { checkWrappedPoolTimeouts };
