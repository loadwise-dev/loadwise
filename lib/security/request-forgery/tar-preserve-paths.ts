// zip-slip-extraction for node-tar: it strips `..` and absolute paths from entry names unless the
// extraction turns that off with `preservePaths: true` (alias `P`), so the option is the hole.
import { ts } from '../../performance/engine/compiler.js';
import { strip } from './shared.js';
import type { CallExpression, Expression, NewExpression, ObjectLiteralExpression, PropertyName } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'zip-slip-extraction';
const message =
  'This tar extraction sets `preservePaths: true`, so entry names keep `..` and absolute paths and a crafted archive can write outside the destination. Remove the option unless the archive is trusted.';
const literalArchiveReason =
  'The archive is a fixed path in the project, which is usually a trusted archive built on purpose; this matters only if that file can be replaced.';

const extractFunctions = new Set(['x', 'extract', 'extractSync']);
const unpackClasses = new Set(['Unpack', 'UnpackSync']);
// The command functions de-alias `P`; the Unpack classes read `preservePaths` only.
const extractPreserveKeys = new Set(['preservePaths', 'P']);
const unpackPreserveKeys = new Set(['preservePaths']);
const fileKeys = new Set(['file', 'f']);

function staticKey(name: PropertyName): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text;
  if (!ts.isComputedPropertyName(name)) return;
  const key = strip(name.expression);
  return ts.isStringLiteralLike(key) ? key.text : undefined;
}

// The value JavaScript keeps: the last assignment of the key. A later spread or a non-literal
// property with the key may override it, so the value is then unknown.
function propertyValue(options: ObjectLiteralExpression, keys: Set<string>): Expression | undefined {
  let value: Expression | undefined;
  for (const property of options.properties) {
    if (ts.isSpreadAssignment(property)) value = undefined;
    else if (property.name && keys.has(staticKey(property.name) ?? ''))
      value = ts.isPropertyAssignment(property) ? strip(property.initializer) : undefined;
  }
  return value;
}

function checkTarOptions(
  node: CallExpression | NewExpression,
  names: Set<string>,
  preserveKeys: Set<string>,
  context: SecurityRuleContext,
) {
  const options = node.arguments?.[0] && strip(node.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (propertyValue(options, preserveKeys)?.kind !== ts.SyntaxKind.TrueKeyword) return;
  const library = context.libraryCall(node);
  const name = library?.method ?? library?.exported;
  if (library?.module !== 'tar' || name === undefined || !names.has(name)) return;
  const archive = propertyValue(options, fileKeys);
  const isLiteralArchive = archive !== undefined && ts.isStringLiteralLike(archive);
  context.report(node, ruleId, message, isLiteralArchive ? literalArchiveReason : undefined);
}

function checkTarExtract(call: CallExpression, context: SecurityRuleContext) {
  checkTarOptions(call, extractFunctions, extractPreserveKeys, context);
}

function checkTarUnpack(expression: NewExpression, context: SecurityRuleContext) {
  checkTarOptions(expression, unpackClasses, unpackPreserveKeys, context);
}

export { checkTarExtract, checkTarUnpack };
