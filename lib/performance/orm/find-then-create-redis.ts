import { ts } from '../../shared/analysis/compiler.js';
import { IOREDIS_PACKAGES, NODE_REDIS_PACKAGES } from '../datastores/redis-client.js';
import { declaredInPackage, propertyName, stringValue } from '../schema/ts-helpers.js';
import { normalized } from './find-then-create-fields.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { CreationSite, LookupSite } from './find-then-create-fields.js';

const redisPackages = [...IOREDIS_PACKAGES, ...NODE_REDIS_PACKAGES];
const redisLookups = new Set(['get', 'exists']);
const redisWrites = new Set(['set']);
const keyField = 'key';
const onlyIfMissing = 'NX';

function redisAccess(call: CallExpression, methods: ReadonlySet<string>, checker: CheckerAdapter) {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || !methods.has(access.name.text)) return;
  return declaredInPackage(access, checker, redisPackages) ? access : undefined;
}

// A fixed marker such as `'1'` or `'locked'` is a claim; a computed value is usually a cache fill,
// where a second writer is harmless.
function isMarker(value: Expression | undefined): boolean {
  const expression = value && ts.skipOuterExpressions(value);
  if (!expression) return false;
  return (
    ts.isStringLiteral(expression) ||
    ts.isNoSubstitutionTemplateLiteral(expression) ||
    ts.isNumericLiteral(expression) ||
    expression.kind === ts.SyntaxKind.TrueKeyword ||
    expression.kind === ts.SyntaxKind.FalseKeyword
  );
}

// ioredis `'NX'` and node-redis `{ NX: true }` or `{ condition: 'NX' }` already make the write
// conditional; `{ NX: false }` does not.
function writesOnlyIfMissing(options: readonly Expression[]): boolean {
  return options.some((option) => {
    const expression = ts.skipOuterExpressions(option);
    if (ts.isStringLiteral(expression)) return expression.text.toUpperCase() === onlyIfMissing;
    if (!ts.isObjectLiteralExpression(expression)) return false;
    return expression.properties.some((property) => {
      if (!ts.isPropertyAssignment(property)) return false;
      const value = ts.skipOuterExpressions(property.initializer);
      const name = propertyName(property);
      if (name === onlyIfMissing) return value.kind !== ts.SyntaxKind.FalseKeyword;
      return name === 'condition' && stringValue(value) === onlyIfMissing;
    });
  });
}

/** A Redis `get(key)` or `exists(key)` on an ioredis or node-redis client. */
function redisLookupOf(call: CallExpression, checker: CheckerAdapter): LookupSite | undefined {
  const access = redisAccess(call, redisLookups, checker);
  if (!access || call.arguments.length !== 1) return;
  return {
    library: 'redis',
    model: 'redis',
    table: undefined,
    call,
    method: access.name.text,
    fields: new Map([[keyField, normalized(call.arguments[0])]]),
  };
}

/** A Redis `set(key, marker)` without `NX`. */
function redisCreationOf(call: CallExpression, checker: CheckerAdapter): CreationSite | undefined {
  const access = redisAccess(call, redisWrites, checker);
  const [key, value, ...options] = call.arguments;
  if (!access || !key || !isMarker(value) || writesOnlyIfMissing(options)) return;
  return {
    library: 'redis',
    model: 'redis',
    table: undefined,
    node: access.name,
    method: 'set',
    fields: new Map([[keyField, normalized(key)]]),
  };
}

export { redisLookupOf, redisCreationOf };
