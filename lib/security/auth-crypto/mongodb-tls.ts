// MongoDB driver and Mongoose TLS options, and connection-string parameters, that skip certificate
// or hostname verification.
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { fileMentions, propertyKeyName } from './shared.js';
import { isOverriddenAtEveryUse, reportTlsOverride, settingValue } from './transport-and-ciphers.js';
import type {
  Node,
  NoSubstitutionTemplateLiteral,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  StringLiteral,
  TemplateLiteralLikeNode,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

// Options that turn verification off when true; `sslValidate` is the driver 4 name, off when false.
const insecureWhenTrue = new Set(['tlsAllowInvalidCertificates', 'tlsAllowInvalidHostnames', 'tlsInsecure']);
const legacyValidateOption = 'sslValidate';
const connectionString = /^mongodb(?:\+srv)?:\/\//i;
// Stands in for a template substitution, whose value is unknown.
const substitution = '\u0000';

function message(option: string) {
  return `The MongoDB option \`${option}\` turns off TLS certificate or hostname verification. Remove it and pass the private CA with \`tlsCAFile\` instead.`;
}

// `{ ...{ tlsInsecure: true }, tlsInsecure: false }`: an enclosing object the literal is spread into
// may replace the option; any other effective property there, or an unknown one, wins.
function isReplacedByEnclosingObject(property: PropertyAssignment | ShorthandPropertyAssignment, key: string) {
  let value: Node = property.parent;
  for (;;) {
    while (ts.isOuterExpression(value.parent)) value = value.parent;
    if (!ts.isSpreadAssignment(value.parent)) return false;
    const enclosing = value.parent.parent;
    if (effectiveProperty(enclosing, key) !== property) return true;
    value = enclosing;
  }
}

function checkMongoTlsOption(property: PropertyAssignment | ShorthandPropertyAssignment, context: SecurityRuleContext) {
  const key = propertyKeyName(property.name);
  if (key === undefined) return;
  const disabledValue = insecureWhenTrue.has(key) ? true : key === legacyValidateOption ? false : undefined;
  if (disabledValue === undefined || settingValue(property, context.checker) !== disabledValue) return;
  if (effectiveProperty(property.parent, key) !== property || isReplacedByEnclosingObject(property, key)) return;
  if (isOverriddenAtEveryUse(property, key, context)) return;
  if (key === legacyValidateOption && !fileMentions(context.sourceFile, ['mongo', 'Mongo'])) return;
  reportTlsOverride(property, context, message(key));
}

// The first insecure option the query string sets to `true`, with substitutions left unknown.
function insecureUriOption(uri: string) {
  const query = uri.indexOf('?');
  if (query < 0) return;
  for (const parameter of uri.slice(query + 1).split('&')) {
    const [name, value] = parameter.split('=');
    const option = [...insecureWhenTrue].find((candidate) => candidate.toLowerCase() === name.toLowerCase());
    if (option && value?.toLowerCase() === 'true') return option;
  }
}

// `mongodb://host/db?tls=true&tlsInsecure=true`, also as a template literal starting with the
// scheme, which is read once from its head.
function checkMongoTlsUri(
  literal: StringLiteral | NoSubstitutionTemplateLiteral | TemplateLiteralLikeNode,
  context: SecurityRuleContext,
) {
  if (ts.isTemplateMiddle(literal) || ts.isTemplateTail(literal)) return;
  if (!fileMentions(context.sourceFile, ['mongodb']) || !connectionString.test(literal.text)) return;
  const template = ts.isTemplateHead(literal) ? literal.parent : undefined;
  const uri = template
    ? [literal.text, ...template.templateSpans.map((span) => span.literal.text)].join(substitution)
    : literal.text;
  const option = insecureUriOption(uri);
  if (option && !isSetByClientOptions(template ?? literal, option))
    reportTlsOverride(literal, context, message(option));
}

// `new MongoClient(uri, { tlsInsecure: false })`: the driver lets the options object override
// the connection string.
function isSetByClientOptions(uri: Node, option: string) {
  let value: Node = uri;
  while (ts.isOuterExpression(value.parent)) value = value.parent;
  const client = value.parent;
  if (!(ts.isNewExpression(client) || ts.isCallExpression(client)) || client.arguments?.[0] !== value) return false;
  const options = client.arguments[1] && ts.skipOuterExpressions(client.arguments[1]);
  return !!options && ts.isObjectLiteralExpression(options) && effectiveProperty(options, option) !== undefined;
}

export { checkMongoTlsOption, checkMongoTlsUri };
