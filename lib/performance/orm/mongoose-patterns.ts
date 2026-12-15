// mongoose-aggregate-uncast-id: Mongoose does not auto-cast strings to ObjectId inside aggregate()
// $match stages. mongoose-hydrate-for-to-object: Hydrating a Mongoose Document only to immediately
// convert it via .toObject()/.toJSON().
import { ts } from '../../shared/analysis/compiler.js';
import { referencesOf } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, initializerOf, propertyName, resolvedSymbol } from '../schema/ts-helpers.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import type {
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const UNCAST_ID_RULE = 'mongoose-aggregate-uncast-id';
const HYDRATE_RULE = 'mongoose-hydrate-for-to-object';
const MONGOOSE_PACKAGES = ['mongoose'];
const FIND_METHODS = new Set(['find', 'findOne', 'findById']);
const OBJECT_ID_NAMES = new Set(['ObjectId', 'createFromHexString', 'createFromTime']);
const TO_PLAIN_METHODS = new Set(['toObject', 'toJSON']);
// Query builder calls that keep the chain a query, so a `.lean()` after them still skips hydration.
const QUERY_MODIFIERS = new Set(['select', 'sort', 'limit', 'skip', 'where', 'populate', 'session', 'exec', 'lean']);
function isNullComparisonOperator(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.EqualsEqualsToken ||
    kind === ts.SyntaxKind.EqualsEqualsEqualsToken ||
    kind === ts.SyntaxKind.ExclamationEqualsToken ||
    kind === ts.SyntaxKind.ExclamationEqualsEqualsToken
  );
}
// A schema with a String `_id` (UUID keys) stores strings, so matching `_id` against a string is
// correct there.
const STRING_ID_SCHEMA =
  /\b_id\s*:\s*(?:\{[^{}]*\btype\s*:\s*)?(?:(?:mongoose\.)?(?:Schema\.Types\.)?String\b|['"]String['"])/;
// Schema-level toObject/toJSON options or overrides (transforms that strip secrets, virtuals) run
// only on hydrated documents, so `.lean()` would change the output.
const PLAIN_OUTPUT_CUSTOMIZATION =
  /\b(?:toJSON|toObject)\s*:|\.set\(\s*['"](?:toJSON|toObject)['"]|\bmethods\.(?:toJSON|toObject)\b/;

const programScans = new WeakMap<ProgramAdapter, Map<RegExp, boolean>>();

function programSourceMatches(program: ProgramAdapter, pattern: RegExp): boolean {
  const files = program?.getSourceFiles?.() ?? program?.getToolingSourceFiles?.();
  if (!files) return false;
  const scans = programScans.get(program) ?? new Map<RegExp, boolean>();
  programScans.set(program, scans);
  const known = scans.get(pattern);
  if (known !== undefined) return known;
  const matches = files.some(
    (file) => !file.isDeclarationFile && !/[\\/]node_modules[\\/]/.test(file.fileName) && pattern.test(file.text),
  );
  scans.set(pattern, matches);
  return matches;
}

function sourceValue(node: Expression, checker: CheckerAdapter): Node {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return value;
  const initializer = initializerOf(value, checker);
  if (initializer) return initializer;
  const declaration = resolvedSymbol(value, checker)?.valueDeclaration;
  if (!declaration || !ts.isExportAssignment(declaration)) return value;
  const exported = ts.skipOuterExpressions(declaration.expression);
  return initializerOf(exported, checker) ?? exported;
}

function overrideReceiver(expression: Expression): Expression | undefined {
  if (ts.isCallExpression(expression) && ts.isPropertyAccessExpression(expression.expression)) {
    const [option] = expression.arguments;
    if (
      expression.expression.name.text === 'set' &&
      option &&
      ts.isStringLiteralLike(option) &&
      TO_PLAIN_METHODS.has(option.text)
    )
      return expression.expression.expression;
  }
  if (!ts.isBinaryExpression(expression) || expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = expression.left;
  if (!ts.isPropertyAccessExpression(target) || !TO_PLAIN_METHODS.has(target.name.text)) return;
  const methods = target.expression;
  if (ts.isPropertyAccessExpression(methods) && methods.name.text === 'methods') return methods.expression;
}

// Overrides can be registered after construction, alongside entirely unrelated schemas.
function hasConversionOverride(schema: Node, checker: CheckerAdapter): boolean {
  const source = schema.getSourceFile();
  if (!PLAIN_OUTPUT_CUSTOMIZATION.test(source.text)) return false;
  for (const statement of source.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const receiver = overrideReceiver(statement.expression);
    if (receiver && sourceValue(receiver, checker) === schema) return true;
  }
  return false;
}

function modelSchemaMatches(call: CallExpression, checker: CheckerAdapter, pattern: RegExp): boolean {
  const method = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(method)) return false;
  const model = sourceValue(method.expression, checker);
  if (!ts.isCallExpression(model) || !model.arguments[1]) return false;
  const schema = sourceValue(model.arguments[1], checker);
  if (pattern.test(schema.getText())) return true;
  if (
    (ts.isNewExpression(schema) || ts.isCallExpression(schema)) &&
    schema.arguments?.some((argument) => pattern.test(sourceValue(argument, checker).getText()))
  )
    return true;
  return pattern === PLAIN_OUTPUT_CUSTOMIZATION && hasConversionOverride(schema, checker);
}

// Mongoose only: Sequelize and other ORMs also name their base class `Model` and offer
// findOne/toJSON. Without mongoose types, declaredInPackage still accepts a receiver initialized
// from `mongoose.model(...)` / `model(...)`.
function isMongooseCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) && declaredInPackage(callee, checker, MONGOOSE_PACKAGES);
}

function calledName(call: CallExpression | NewExpression): string | undefined {
  const target = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(target)) return target.text;
  if (ts.isPropertyAccessExpression(target)) return target.name.text;
}

function isObjectIdExpression(node: Node): boolean {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isNewExpression(value) && !ts.isCallExpression(value)) return false;
  const name = calledName(value);
  return name !== undefined && OBJECT_ID_NAMES.has(name);
}

// Only a plain string type: a union such as `string | ObjectId` may already hold an ObjectId.
function isStringTypedOrLiteral(node: Node, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(node);
  if (ts.isStringLiteralLike(value) || ts.isTemplateExpression(value)) return true;
  const type = checker.getTypeAtLocation(value);
  return Boolean(type && type.flags & (ts.TypeFlags.String | ts.TypeFlags.StringLiteral));
}

function matchFilter(element: Expression): ObjectLiteralExpression | undefined {
  const stage = ts.skipOuterExpressions(element);
  if (!ts.isObjectLiteralExpression(stage)) return;
  const matchProp = stage.properties.find((prop) => propertyName(prop) === '$match');
  if (!matchProp || !ts.isPropertyAssignment(matchProp)) return;
  const filter = ts.skipOuterExpressions(matchProp.initializer);
  return ts.isObjectLiteralExpression(filter) ? filter : undefined;
}

function idValue(prop: ObjectLiteralElementLike): Expression | undefined {
  if (propertyName(prop) !== '_id') return;
  if (ts.isShorthandPropertyAssignment(prop)) return prop.name;
  if (ts.isPropertyAssignment(prop)) return prop.initializer;
}

function isUncastStringId(value: Expression, checker: CheckerAdapter): boolean {
  if (isObjectIdExpression(value)) return false;
  if (ts.isObjectLiteralExpression(ts.skipOuterExpressions(value))) return false;
  return isStringTypedOrLiteral(value, checker);
}

const replacesDocumentId = new Set([
  '$group',
  '$bucket',
  '$bucketAuto',
  '$replaceRoot',
  '$replaceWith',
  '$count',
  '$facet',
  '$sortByCount',
]);

function changesId(element: Expression): boolean {
  const stage = ts.skipOuterExpressions(element);
  if (!ts.isObjectLiteralExpression(stage)) return true;
  return stage.properties.some((property) => {
    const name = propertyName(property);
    if (!name || replacesDocumentId.has(name)) return true;
    if (!['$project', '$set', '$addFields'].includes(name) || !ts.isPropertyAssignment(property)) return false;
    const projection = ts.skipOuterExpressions(property.initializer);
    if (!ts.isObjectLiteralExpression(projection)) return true;
    return projection.properties.some((field) => {
      if (propertyName(field) !== '_id') return ts.isSpreadAssignment(field);
      if (name !== '$project' || !ts.isPropertyAssignment(field)) return true;
      const value = ts.skipOuterExpressions(field.initializer);
      return value.kind !== ts.SyntaxKind.TrueKeyword && !(ts.isNumericLiteral(value) && value.text === '1');
    });
  });
}

function checkAggregateUncastId(call: CallExpression, context: PerformanceRuleContext): void {
  const pipeline = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!pipeline || !ts.isArrayLiteralExpression(pipeline)) return;
  if (modelSchemaMatches(call, context.checker, STRING_ID_SCHEMA)) return;
  for (const element of pipeline.elements) {
    if (changesId(element)) break;
    const filter = matchFilter(element);
    if (!filter) continue;
    for (const prop of filter.properties) {
      const value = idValue(prop);
      if (!value || !isUncastStringId(value, context.checker)) continue;
      context.report(
        value,
        UNCAST_ID_RULE,
        'Mongoose does not auto-cast strings to ObjectId inside `aggregate()` `$match` stages, so matching `_id` against a plain string silently returns no documents. Wrap the value in `new Types.ObjectId(id)`.',
      );
    }
  }
}

// The outermost call of `Model.findById(id).select(...)...`, or undefined when the chain already
// calls `.lean()`.
function queryChainEnd(call: CallExpression): CallExpression | undefined {
  let current = call;
  for (;;) {
    const access = current.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== current) return current;
    const next = access.parent;
    if (!QUERY_MODIFIERS.has(access.name.text) || !ts.isCallExpression(next) || next.expression !== access) {
      return current;
    }
    if (access.name.text === 'lean') return;
    current = next;
  }
}

// `value.toObject()` / `value?.toJSON()` with no options: options such as `{ virtuals: true }` need
// a Document.
function isPlainConversion(value: Node): boolean {
  const access = value.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== value) return false;
  if (!TO_PLAIN_METHODS.has(access.name.text)) return false;
  const call = access.parent;
  return ts.isCallExpression(call) && call.expression === access && call.arguments.length === 0;
}

// `docs.map((doc) => doc.toObject())`
function isMappedToPlain(value: Node): boolean {
  const access = value.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== value || access.name.text !== 'map') return false;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access || call.arguments.length !== 1) return false;
  const callback = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isArrowFunction(callback) || callback.parameters.length !== 1 || ts.isBlock(callback.body)) return false;
  const parameter = callback.parameters[0].name;
  const body = ts.skipOuterExpressions(callback.body);
  if (!ts.isCallExpression(body) || !ts.isPropertyAccessExpression(body.expression)) return false;
  const receiver = body.expression.expression;
  return (
    ts.isIdentifier(parameter) &&
    ts.isIdentifier(receiver) &&
    receiver.text === parameter.text &&
    isPlainConversion(receiver)
  );
}

function convertsToPlain(value: Node): boolean {
  return isPlainConversion(value) || isMappedToPlain(value);
}

function isNullLiteral(node: Node): boolean {
  const value = ts.skipOuterExpressions(node);
  return value.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(value) && value.text === 'undefined');
}

// `if (!doc)`, `doc ? ... : ...`, `doc === null`: a not-found check, which a lean result supports
// the same way.
function isPresenceCheck(reference: Node): boolean {
  const parent = reference.parent;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isIfStatement(parent)) return parent.expression === reference;
  if (ts.isConditionalExpression(parent)) return parent.condition === reference;
  if (ts.isBinaryExpression(parent) && isNullComparisonOperator(parent.operatorToken.kind)) {
    return isNullLiteral(parent.left === reference ? parent.right : parent.left);
  }
  return false;
}

// True when the stored result is only null-checked and converted: any other use (save, instance
// methods, virtuals, passing it on) needs the hydrated Document.
function variableOnlyConvertedToPlain(declaration: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const scope = ts.findAncestor(declaration, ts.isBlock);
  if (!scope) return false;
  const references = referencesOf(declaration.name, scope, checker);
  return (
    references.some(convertsToPlain) &&
    references.every((reference) => convertsToPlain(reference) || isPresenceCheck(reference))
  );
}

function hydratesOnlyToConvert(call: CallExpression, checker: CheckerAdapter): boolean {
  const chainEnd = queryChainEnd(call);
  if (!chainEnd) return false;
  const awaited = awaitedResult(chainEnd);
  if (!awaited) return false;
  const result = outsideWrappers(awaited);
  if (convertsToPlain(result)) return true;
  const declaration = result.parent;
  return (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer === result &&
    variableOnlyConvertedToPlain(declaration, checker)
  );
}

function checkHydrateForToObject(call: CallExpression, context: PerformanceRuleContext): void {
  if (!hydratesOnlyToConvert(call, context.checker)) return;
  if (modelSchemaMatches(call, context.checker, PLAIN_OUTPUT_CUSTOMIZATION)) return;
  context.report(
    call,
    HYDRATE_RULE,
    'This query hydrates Mongoose documents only to convert them to plain objects. Before using `.lean()`, verify that the output preserves field redactions and other schema or plugin transformations.',
  );
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method === 'aggregate' && isMongooseCall(call, context.checker)) {
    checkAggregateUncastId(call, context);
  } else if (FIND_METHODS.has(method) && isMongooseCall(call, context.checker)) {
    checkHydrateForToObject(call, context);
  }
}

export { check, programSourceMatches };
