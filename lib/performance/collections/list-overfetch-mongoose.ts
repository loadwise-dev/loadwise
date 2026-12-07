// list-query-overfetch for Mongoose: an awaited `Model.find()` without a projection or `.select()`
// on a schema with Buffer, Mixed, Map or subdocument-array fields.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { calleeName, declaredInPackage, initializerOf, objectProperty, propertyName } from '../schema/ts-helpers.js';
import type {
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'list-query-overfetch';
// A small page of wide rows is cheap enough that the projection advice is not worth the noise.
const SMALL_PAGE_ROWS = 100;
const MONGOOSE_PACKAGES = ['mongoose'];
// Chain steps that neither project nor bound the rows; any other step (a cursor, setOptions, a
// stored query) keeps the rule quiet.
const NEUTRAL_CHAIN_STEPS = new Set(['sort', 'skip', 'lean', 'populate', 'where', 'session', 'exec', 'collation']);
const WIDE_TYPE_NAMES = new Map([
  ['Buffer', 'Buffer'],
  ['Mixed', 'Mixed'],
  ['Object', 'Mixed'],
  ['Map', 'Map'],
]);
const SUBDOCUMENT_ARRAY = 'subdocument array';

interface WideField {
  name: string;
  kind: string;
}

function isNullish(node: Expression): boolean {
  return (
    node.kind === ts.SyntaxKind.NullKeyword ||
    (ts.isIdentifier(node) && node.text === 'undefined') ||
    ts.isVoidExpression(node)
  );
}

function isMongooseSchema(node: Node | undefined, checker: CheckerAdapter): node is NewExpression {
  return !!node && ts.isNewExpression(node) && declaredInPackage(node.expression, checker, MONGOOSE_PACKAGES);
}

// `[{ title: String }]` or `[commentSchema]`: every document carries a whole list of subdocuments.
function isSubdocumentArray(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isArrayLiteralExpression(value) || value.elements.length !== 1) return false;
  const element = unwrap(value.elements[0]);
  if (ts.isObjectLiteralExpression(element)) return element.properties.length > 0 && !objectProperty(element, 'type');
  return ts.isIdentifier(element) && isMongooseSchema(initializerOf(element, checker), checker);
}

// `Buffer`, `Schema.Types.Mixed`, `Object`, `Map`, `{}` or a subdocument array; undefined for any
// other type.
function wideKind(type: Expression, checker: CheckerAdapter): string | undefined {
  if (ts.isObjectLiteralExpression(type) && !type.properties.length) return 'Mixed';
  if (ts.isIdentifier(type) || ts.isPropertyAccessExpression(type)) {
    const name = ts.isIdentifier(type) ? type.text : type.name.text;
    return WIDE_TYPE_NAMES.get(name);
  }
  return isSubdocumentArray(type, checker) ? SUBDOCUMENT_ARRAY : undefined;
}

function wideFields(definition: ObjectLiteralExpression, prefix: string, checker: CheckerAdapter): WideField[] {
  const fields: WideField[] = [];
  for (const property of definition.properties) {
    const name = propertyName(property);
    if (!name || !ts.isPropertyAssignment(property)) continue;
    const value = unwrap(property.initializer);
    const path = prefix + name;
    const type = objectProperty(value, 'type');
    // An object without `type` is a nested path whose own fields load with the document.
    if (ts.isObjectLiteralExpression(value) && value.properties.length && !type) {
      fields.push(...wideFields(value, `${path}.`, checker));
      continue;
    }
    const kind = wideKind(type ? unwrap(type) : value, checker);
    if (kind) fields.push({ name: path, kind });
  }
  return fields;
}

// `AuditLog` -> the definition object of `mongoose.model('AuditLog', new Schema({...}))`.
function schemaDefinition(receiver: Expression, checker: CheckerAdapter): ObjectLiteralExpression | undefined {
  const value = unwrap(receiver);
  if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return;
  const modelCall = initializerOf(value, checker);
  if (!modelCall || !ts.isCallExpression(modelCall) || calleeName(modelCall) !== 'model') return;
  if (!declaredInPackage(modelCall.expression, checker, MONGOOSE_PACKAGES)) return;
  const schemaArgument = modelCall.arguments[1] && unwrap(modelCall.arguments[1]);
  const schema =
    schemaArgument && ts.isIdentifier(schemaArgument) ? initializerOf(schemaArgument, checker) : schemaArgument;
  if (!isMongooseSchema(schema, checker)) return;
  const definition = schema.arguments?.[0] && unwrap(schema.arguments[0]);
  return definition && ts.isObjectLiteralExpression(definition) ? definition : undefined;
}

function isSmallOrUnknownLimit(step: CallExpression): boolean {
  const limit = step.arguments[0] && unwrap(step.arguments[0]);
  return !limit || !ts.isNumericLiteral(limit) || Number(limit.text) <= SMALL_PAGE_ROWS;
}

// Whether the awaited query chain leaves every field loaded on a page that may be large.
function chainLoadsAllFields(call: CallExpression): boolean {
  let current: Node = call;
  while (ts.isPropertyAccessExpression(current.parent) && ts.isCallExpression(current.parent.parent)) {
    const name = current.parent.name.text;
    const step = current.parent.parent;
    if (step.expression !== current.parent) return false;
    if (name === 'limit') {
      if (isSmallOrUnknownLimit(step)) return false;
    } else if (!NEUTRAL_CHAIN_STEPS.has(name)) return false;
    current = step;
  }
  // A query kept in a variable or returned may still be narrowed elsewhere.
  return ts.isAwaitExpression(unwrapParents(current).parent);
}

function unwrapParents(node: Node): Node {
  let current = node;
  while (ts.isParenthesizedExpression(current.parent)) current = current.parent;
  return current;
}

function checkMongoose(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext): void {
  if (access.name.text !== 'find' || !declaredInPackage(access, context.checker, MONGOOSE_PACKAGES)) return;
  // A projection or options argument (which may hold one, or a limit) keeps the rule quiet.
  const [, projection, options] = call.arguments;
  if (options || (projection && !isNullish(unwrap(projection)))) return;
  if (!chainLoadsAllFields(call)) return;
  const definition = schemaDefinition(access.expression, context.checker);
  if (!definition) return;
  const wide = wideFields(definition, '', context.checker);
  if (!wide.length) return;
  const labels = wide.map((field) => `${field.name} (${field.kind})`).join(', ');
  context.report(
    access.name,
    RULE_ID,
    `find() has no projection and loads large fields for every document (${labels}). Select only the fields the list needs with \`.select()\` and load details when one document is opened. Ignore if every field is shown.`,
  );
}

export { checkMongoose };
