// MongoDB driver and Mongoose TLS options, and connection-string parameters, that skip certificate
// or hostname verification.
import { ts } from '../../shared/analysis/compiler.js';
import {
  effectiveProperty,
  outermostExpression,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { fileMentions, moduleBinding, referencesOf, resolveConstant, variableDeclarationOf } from './shared.js';
import { isOverriddenAtEveryUse, reportTlsOverride, settingValue } from './transport-and-ciphers.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  NewExpression,
  Node,
  NoSubstitutionTemplateLiteral,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  StringLiteral,
  TemplateLiteralLikeNode,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

// Options that turn verification off when true; `sslValidate` is the driver 4 name, off when false.
const insecureWhenTrue = new Set(['tlsAllowInvalidCertificates', 'tlsAllowInvalidHostnames', 'tlsInsecure']);
const legacyValidateOption = 'sslValidate';
const connectionString = /^mongodb(?:\+srv)?:\/\//i;
// Stands in for a template substitution, whose value is unknown.
const substitution = '\u0000';

function message(option: string, isMongo: boolean) {
  return isMongo
    ? `The MongoDB option \`${option}\` turns off TLS certificate or hostname verification. Remove it and pass the private CA with \`tlsCAFile\` instead.`
    : `The option \`${option}\` turns off TLS certificate or hostname verification. Remove it and trust the private CA through the client's CA option instead.`;
}

function usesMongo(context: SecurityRuleContext) {
  return fileMentions(context.sourceFile, ['mongo', 'Mongo']) ?? false;
}

// The value an insecure option turns verification off with, or undefined for any other key.
function disabledValueOf(key: string) {
  return insecureWhenTrue.has(key) ? true : key === legacyValidateOption ? false : undefined;
}

// An override counts only when its value is known: a safe one turns verification back on, an
// unsafe one is reported where it is written. Spreads and computed values may hold anything.
function isKnownSetting(effective: ReturnType<typeof effectiveProperty>, checker: SecurityRuleContext['checker']) {
  if (effective === undefined || effective === 'unknown') return false;
  if (!ts.isPropertyAssignment(effective) && !ts.isShorthandPropertyAssignment(effective)) return false;
  return settingValue(effective, checker) !== undefined;
}

// `{ ...{ tlsInsecure: true }, tlsInsecure: false }`: an enclosing object the literal is spread into
// may replace the option with a later property whose value is known.
function isReplacedByEnclosingObject(
  property: PropertyAssignment | ShorthandPropertyAssignment,
  key: string,
  context: SecurityRuleContext,
) {
  let value: Node = property.parent;
  for (;;) {
    while (ts.isOuterExpression(value.parent)) value = value.parent;
    if (!ts.isSpreadAssignment(value.parent)) return false;
    const enclosing = value.parent.parent;
    const effective = effectiveProperty(enclosing, key);
    if (effective !== property && isKnownSetting(effective, context.checker)) return true;
    value = enclosing;
  }
}

function checkMongoTlsOption(property: PropertyAssignment | ShorthandPropertyAssignment, context: SecurityRuleContext) {
  const key = staticPropertyName(property.name);
  const disabledValue = key === undefined ? undefined : disabledValueOf(key);
  if (key === undefined || disabledValue === undefined) return;
  if (settingValue(property, context.checker) !== disabledValue) return;
  if (effectiveProperty(property.parent, key) !== property || isReplacedByEnclosingObject(property, key, context))
    return;
  if (isOverriddenAtEveryUse(property, key, context, (effective) => isKnownSetting(effective, context.checker))) return;
  if (key === legacyValidateOption && !usesMongo(context)) return;
  reportTlsOverride(property, context, message(key, usesMongo(context)));
}

// `options.tlsInsecure = true` or `options.sslValidate = false`, in a file that uses MongoDB: a member
// assignment has no object literal to tell the driver apart.
function checkMongoTlsAssignment(assignment: BinaryExpression, context: SecurityRuleContext) {
  if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = ts.skipOuterExpressions(assignment.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  const computed = ts.isElementAccessExpression(target) && resolveConstant(target.argumentExpression, context.checker);
  const key = computed && ts.isStringLiteralLike(computed) ? computed.text : staticMemberName(target);
  const disabledValue = key === undefined ? undefined : disabledValueOf(key);
  if (key === undefined || disabledValue === undefined || !usesMongo(context)) return;
  const kind = resolveConstant(assignment.right, context.checker).kind;
  if (kind === (disabledValue ? ts.SyntaxKind.TrueKeyword : ts.SyntaxKind.FalseKeyword))
    reportTlsOverride(assignment, context, message(key, true));
}

// `%74rue` is `true` to the driver; a malformed escape is left as written.
function decodeUriComponent(text: string) {
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
}

// The first insecure query option, with substitutions left unknown.
function insecureUriOption(uri: string) {
  const [address] = uri.split('#', 1);
  const query = address.indexOf('?');
  if (query < 0) return;
  for (const parameter of address.slice(query + 1).split('&')) {
    const separator = parameter.indexOf('=');
    if (separator < 0) continue;
    const name = decodeUriComponent(parameter.slice(0, separator)).toLowerCase();
    const value = decodeUriComponent(parameter.slice(separator + 1)).toLowerCase();
    if (name === legacyValidateOption.toLowerCase() && value === 'false') return legacyValidateOption;
    const option = [...insecureWhenTrue].find((candidate) => candidate.toLowerCase() === name);
    if (option && value === 'true') return option;
  }
}

// The text a template substitution provably inserts: a boolean, number or string literal.
function substitutionText(expression: Node) {
  const value = ts.skipOuterExpressions(expression);
  if (value.kind === ts.SyntaxKind.TrueKeyword) return 'true';
  if (value.kind === ts.SyntaxKind.FalseKeyword) return 'false';
  return ts.isStringLiteralLike(value) || ts.isNumericLiteral(value) ? value.text : substitution;
}

// `mongodb://host/db?tls=true&tlsInsecure=true`, also as a template literal starting with the
// scheme, which is read once from its head. The scheme itself is the MongoDB evidence.
function checkMongoTlsUri(
  literal: StringLiteral | NoSubstitutionTemplateLiteral | TemplateLiteralLikeNode,
  context: SecurityRuleContext,
) {
  if (ts.isTemplateMiddle(literal) || ts.isTemplateTail(literal)) return;
  if (!connectionString.test(literal.text)) return;
  const template = ts.isTemplateHead(literal) ? literal.parent : undefined;
  const uri = template
    ? literal.text +
      template.templateSpans
        .map((span) => (ts.isTemplateSpan(span) ? substitutionText(span.expression) : substitution) + span.literal.text)
        .join('')
    : literal.text;
  const option = insecureUriOption(uri);
  if (option && !isSetByClientOptions(template ?? literal, option, context))
    reportTlsOverride(literal, context, message(option, true));
}

function isMongoClientConstructor(call: NewExpression, context: SecurityRuleContext) {
  const { checker } = context;
  const constructor = resolveConstant(call.expression, checker);
  if (ts.isPropertyAccessExpression(constructor) || ts.isElementAccessExpression(constructor)) {
    const owner = moduleBinding(resolveConstant(constructor.expression, checker), checker);
    return (
      owner?.module === 'mongodb' &&
      (owner.exported === '*' || owner.exported === 'default') &&
      staticMemberName(constructor) === 'MongoClient'
    );
  }
  const binding = moduleBinding(constructor, checker);
  return binding?.module === 'mongodb' && binding.exported === 'MongoClient';
}

function isMongoClientCall(call: CallExpression | NewExpression, context: SecurityRuleContext) {
  if (ts.isNewExpression(call)) return isMongoClientConstructor(call, context);
  const callee = ts.skipOuterExpressions(call.expression);
  const target = ts.isPropertyAccessExpression(callee) ? ts.skipOuterExpressions(callee.expression) : callee;
  const binding = moduleBinding(target, context.checker);
  if (!binding) return false;
  if (ts.isPropertyAccessExpression(callee) && binding.exported !== '*' && binding.exported !== 'default') return false;
  const library = context.libraryCall(call);
  if (library?.tier !== 'import' || library.module !== binding.module) return false;
  const method = library.method ?? library.exported;
  return library.module === 'mongoose' && (method === 'connect' || method === 'createConnection');
}

// An inline literal or a local const object handed directly to a single client cannot be mutated
// through an earlier alias. A const binding alone says nothing about the object's fields.
function clientOptions(argument: Expression, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const declaration = variableDeclarationOf(value, context.checker);
  if (!declaration?.initializer || !ts.isIdentifier(declaration.name)) return;
  if (declaration.getSourceFile() !== argument.getSourceFile()) return;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  const statement = declaration.parent.parent;
  if (
    ts.isVariableStatement(statement) &&
    ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return;
  if (referencesOf(declaration.name, context.sourceFile, context.checker).some((reference) => reference !== value))
    return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (initializer.end < argument.getStart() && ts.isObjectLiteralExpression(initializer)) return initializer;
}

// A proven client's options take precedence over the connection string.
function isSetByClientOptions(uri: Node, option: string, context: SecurityRuleContext) {
  const value = outermostExpression(uri);
  const client = value.parent;
  if (!(ts.isNewExpression(client) || ts.isCallExpression(client)) || client.arguments?.[0] !== value) return false;
  if (!client.arguments[1] || !isMongoClientCall(client, context)) return false;
  const options = clientOptions(client.arguments[1], context);
  return !!options && isKnownSetting(effectiveProperty(options, option), context.checker);
}

export { checkMongoTlsOption, checkMongoTlsUri, checkMongoTlsAssignment };
