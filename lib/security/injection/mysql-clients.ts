// The `mysql` and `mysql2` drivers: their modules, the pools and connections their factories create,
// and the escaping helpers they document.
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { calledExport, createdBy, methodName } from './shared.js';
import type { CallExpression, Expression, NewExpression } from 'typescript';
import type { CheckerAdapter, RuleContext, SecurityRuleContext, TypeAdapter } from '../../shared/types.js';

type LibraryCallOf = SecurityRuleContext['libraryCall'];

const valueEscapeHelper = 'escape';
const escapeHelpers = new Set([valueEscapeHelper, 'escapeId']);

function isMysqlModule(module: string | undefined) {
  return module === 'mysql' || module === 'mysql2' || !!module?.startsWith('mysql2/');
}

function isMysqlFactory(created: CallExpression | NewExpression, libraryCall: LibraryCallOf) {
  return ts.isCallExpression(created) && isMysqlModule(libraryCall(created)?.module);
}

const scalarTypeFlags =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.Null |
  ts.TypeFlags.Undefined;

function scalarType(type: TypeAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).every(scalarType);
  return hasBitFlag(type.flags, scalarTypeFlags);
}

// `escape()` expands an object into `key` = 'value' pairs, so a request body `{ "password": 1 }`
// turns `password = ?` into an always-true comparison. Only a value that cannot be an object is
// quoted as one literal.
function scalarArgument(argument: Expression | undefined, checker: CheckerAdapter) {
  if (!argument || ts.isSpreadElement(argument)) return false;
  const value = ts.skipOuterExpressions(argument);
  if (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value) || ts.isTemplateExpression(value))
    return true;
  if (
    ts.isCallExpression(value) &&
    (isUnshadowedGlobal(value.expression, 'String', checker) || isUnshadowedGlobal(value.expression, 'Number', checker))
  )
    return true;
  return scalarType(checker.getTypeAtLocation(value));
}

// `mysql.escape(value)`, `pool.escape(value)` or `connection.escapeId(name)`: the driver quotes the
// value as a literal or the name as an identifier. A project's own `escape()` earns no credit.
function isMysqlEscape(
  node: Expression,
  context: Pick<RuleContext, 'checker'> & { libraryCall?: LibraryCallOf },
): boolean {
  const { libraryCall } = context;
  const escape = ts.skipOuterExpressions(node);
  if (!libraryCall || !ts.isCallExpression(escape)) return false;
  const library = libraryCall(escape);
  const helper = calledExport(library) ?? methodName(escape) ?? '';
  if (!escapeHelpers.has(helper)) return false;
  if (helper === valueEscapeHelper && !scalarArgument(escape.arguments[0], context.checker)) return false;
  if (isMysqlModule(library?.module)) return true;
  const callee = ts.skipOuterExpressions(escape.expression);
  const receiver = ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
  return createdBy(receiver, (created) => isMysqlFactory(created, libraryCall), context.checker);
}

export { isMysqlModule, isMysqlFactory, isMysqlEscape };
