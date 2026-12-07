// MongoDB driver and Mongoose TLS options, and connection-string parameters, that skip certificate
// or hostname verification.
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { fileMentions, propertyKeyName } from './shared.js';
import { reportTlsOverride, settingValue } from './transport-and-ciphers.js';
import type {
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
const insecureUriParameter = /[?&](?:tlsAllowInvalidCertificates|tlsAllowInvalidHostnames|tlsInsecure)=true(?![\w-])/i;

function message(option: string) {
  return `The MongoDB option \`${option}\` turns off TLS certificate or hostname verification. Remove it and pass the private CA with \`tlsCAFile\` instead.`;
}

function checkMongoTlsOption(property: PropertyAssignment | ShorthandPropertyAssignment, context: SecurityRuleContext) {
  const key = propertyKeyName(property.name);
  if (key === undefined) return;
  const disabledValue = insecureWhenTrue.has(key) ? true : key === legacyValidateOption ? false : undefined;
  if (disabledValue === undefined || settingValue(property, context.checker) !== disabledValue) return;
  if (effectiveProperty(property.parent, key) !== property) return;
  if (key === legacyValidateOption && !fileMentions(context.sourceFile, ['mongo', 'Mongo'])) return;
  reportTlsOverride(property, context, message(key));
}

// `mongodb://host/db?tls=true&tlsInsecure=true`, also inside a template literal starting with the
// scheme.
function checkMongoTlsUri(
  literal: StringLiteral | NoSubstitutionTemplateLiteral | TemplateLiteralLikeNode,
  context: SecurityRuleContext,
) {
  if (!fileMentions(context.sourceFile, ['mongodb'])) return;
  const parameter = insecureUriParameter.exec(literal.text);
  if (!parameter) return;
  const head = ts.isTemplateMiddle(literal) || ts.isTemplateTail(literal) ? literal.parent.parent.head : literal;
  if (!ts.isStringLiteral(head) && !ts.isNoSubstitutionTemplateLiteral(head) && !ts.isTemplateHead(head)) return;
  if (!connectionString.test(head.text)) return;
  reportTlsOverride(literal, context, message(parameter[0].slice(1, parameter[0].indexOf('='))));
}

export { checkMongoTlsOption, checkMongoTlsUri };
