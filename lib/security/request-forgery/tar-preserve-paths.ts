// zip-slip-extraction for node-tar: it strips `..` and absolute paths from entry names unless the
// extraction turns that off with `preservePaths: true` (alias `P`), so the option is the hole.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, singleUseConstValue } from '../../shared/analysis/ast-semantics.js';
import { strip } from './shared.js';
import type {
  CallExpression,
  Expression,
  NewExpression,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  PropertyName,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'zip-slip-extraction';
const message =
  'This tar extraction sets `preservePaths: true`, so entry names keep `..` and absolute paths and a crafted archive can write outside the destination. Remove the option unless the archive is trusted.';
const literalArchiveReason =
  'The archive is a fixed path in the project, which is usually a trusted archive built on purpose; this matters only if that file can be replaced.';

const extractFunctions = new Set(['x', 'extract', 'extractSync']);
const unpackClasses = new Set(['Unpack', 'UnpackSync']);
const fileKeys = new Set(['file', 'f']);

function staticKey(name: PropertyName): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text;
  if (!ts.isComputedPropertyName(name)) return;
  const key = strip(name.expression);
  return ts.isStringLiteralLike(key) ? key.text : undefined;
}

// A spread or a computed key that is not a literal may set any option.
function setsUnknownKeys(property: ObjectLiteralElementLike) {
  if (ts.isSpreadAssignment(property)) return true;
  const name = property.name;
  return (
    name !== undefined &&
    ts.isComputedPropertyName(name) &&
    !ts.isStringLiteralLike(strip(name.expression)) &&
    !ts.isNumericLiteral(strip(name.expression))
  );
}

// The value JavaScript keeps for a key (its last assignment, unknown after a later spread or
// non-literal key) and the position where the key is first defined, -1 when it is not.
function propertySetting(options: ObjectLiteralExpression, keys: Set<string>) {
  let value: Expression | undefined;
  let first = -1;
  options.properties.forEach((property, index) => {
    if (setsUnknownKeys(property)) value = undefined;
    else if (property.name && keys.has(staticKey(property.name) ?? '')) {
      if (first < 0) first = index;
      value = ts.isPropertyAssignment(property)
        ? strip(property.initializer)
        : ts.isShorthandPropertyAssignment(property)
          ? property.name
          : undefined;
    }
  });
  return { value, first };
}

function propertyValue(options: ObjectLiteralExpression, keys: Set<string>): Expression | undefined {
  return propertySetting(options, keys).value;
}

function isTrue(value: Expression | undefined, checker: CheckerAdapter) {
  const seen = new Set<Expression>();
  while (value && ts.isIdentifier(value)) {
    if (seen.has(value)) return false;
    seen.add(value);
    value = constInitializer(value, checker);
  }
  return value?.kind === ts.SyntaxKind.TrueKeyword;
}

// The Unpack classes read `preservePaths` only; the command functions (`aliased`) also take `P`.
// With both keys set, tar 7 copies the options in key order, so the key defined later wins, and tar
// 8.1 uses `preservePaths`. Report only when both versions keep paths: `preservePaths: true`, and
// `P: true` too unless `preservePaths` is provably defined after it.
function preservesPaths(options: ObjectLiteralExpression, aliased: boolean, checker: CheckerAdapter) {
  const long = propertySetting(options, new Set(['preservePaths']));
  if (!aliased) return isTrue(long.value, checker);
  const short = propertySetting(options, new Set(['P']));
  if (long.first < 0 || short.first < 0) return isTrue(long.first < 0 ? short.value : long.value, checker);
  if (!isTrue(long.value, checker)) return false;
  const known = !options.properties.slice(0, Math.min(long.first, short.first)).some(setsUnknownKeys);
  return isTrue(short.value, checker) || (known && long.first > short.first);
}

function checkTarOptions(
  node: CallExpression | NewExpression,
  names: Set<string>,
  aliased: boolean,
  context: SecurityRuleContext,
) {
  const options = node.arguments?.[0] && singleUseConstValue(node.arguments[0], context.checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (!preservesPaths(options, aliased, context.checker)) return;
  const library = context.libraryCall(node);
  const name = library?.method ?? library?.exported;
  if (library?.module !== 'tar' || name === undefined || !names.has(name)) return;
  const archive = propertyValue(options, fileKeys);
  const isLiteralArchive = archive !== undefined && ts.isStringLiteralLike(archive);
  context.report(node, ruleId, message, isLiteralArchive ? literalArchiveReason : undefined);
}

function checkTarExtract(call: CallExpression, context: SecurityRuleContext) {
  checkTarOptions(call, extractFunctions, true, context);
}

function checkTarUnpack(expression: NewExpression, context: SecurityRuleContext) {
  checkTarOptions(expression, unpackClasses, false, context);
}

export { checkTarExtract, checkTarUnpack };
