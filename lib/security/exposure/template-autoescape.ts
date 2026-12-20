// template-autoescape-disabled: a template engine configured to stop HTML-escaping every value it
// renders.
import { ts } from '../../shared/analysis/compiler.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { importedFrom } from '../bindings.js';
import { objectLiteralOf, findProperty, isFullyLiteral, isTrue, isFalse, unwrap } from './literals.js';
import type { BinaryExpression, CallExpression, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { LibraryCall, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'template-autoescape-disabled';
const message =
  'HTML escaping is turned off for every template this engine renders, so a user-controlled value shown in any view can run as script. Keep escaping on and mark trusted HTML one value at a time.';
const liquidMessage =
  "This liquidjs engine does not HTML-escape the values it renders, so a user-controlled value shown in an HTML view can run as script. Set `outputEscape: 'escape'` and mark trusted HTML with the `raw` filter.";
const toolingReason = 'Runs in CLI or test tooling rather than a server request path.';
// Replacing the escape function with one that returns its input is also how these engines render
// plain text (emails, code, config files), where no HTML escaping is wanted.
const identityEscapeReason =
  'Contextual: an escape function that returns its input is also used to render plain text such as emails or config files; confirm this engine never renders HTML.';
const liquidReason =
  'Contextual: liquidjs leaves output unescaped by default, which is right when it renders text such as emails or config files; confirm this engine never renders HTML.';
// Handlebars also renders SQL, CQL, JSON and webhook bodies, where `noEscape` is required; only a file that
// visibly renders HTML keeps the finding at default level.
const plainTextHandlebarsReason =
  'Contextual: Handlebars with noEscape also renders plain text such as SQL statements, JSON or webhook bodies, and this file shows no HTML rendering; confirm this template never produces HTML.';
const htmlRenderingContext =
  /\bres\.(?:send|write|end|render)\s*\(|\.(?:inner|outer)HTML\b|dangerouslySetInnerHTML|text\/html|\.(?:html?|hbs|handlebars)['"`]|\bhtml\s*:|\bapp\.engine\s*\(|view engine/;
// Module -> function -> [index of the options argument, option name, value that disables escaping].
type EscapeSetting = readonly [
  argumentIndex: number,
  optionName: string,
  disables: (node: Node | undefined) => boolean,
];
const escapeSettings: Record<string, Record<string, EscapeSetting>> = {
  swig: { setDefaults: [0, 'autoescape', isFalse] },
  nunjucks: { configure: [-1, 'autoescape', isFalse], Environment: [1, 'autoescape', isFalse] },
  handlebars: { compile: [1, 'noEscape', isTrue], precompile: [1, 'noEscape', isTrue] },
  eta: { Eta: [0, 'autoEscape', isFalse], configure: [0, 'autoEscape', isFalse] },
};
// ejs function -> index of its options argument; ejs reads the escape function from `escape` or
// `escapeFunction`.
const ejsOptionIndex: Record<string, number> = { render: 2, compile: 1, renderFile: 2 };
const ejsEscapeOptions = ['escape', 'escapeFunction'];
// express-handlebars passes `compilerOptions` on to Handlebars `compile`.
const expressHandlebarsFactories = new Set(['default', 'create', 'engine', 'ExpressHandlebars']);
const escapeMethods = new Set([
  'setDefaults',
  'configure',
  'Environment',
  'compile',
  'precompile',
  'Eta',
  'render',
  'renderFile',
  'create',
  'engine',
  'ExpressHandlebars',
  'Liquid',
]);

function report(node: Node, context: SecurityRuleContext, text = message, contextualReason?: string) {
  const runtime = classifyExecutionContext(context.sourceFile).runtime;
  const reason = runtime === 'cli-tooling' || runtime === 'test-fixture' ? toolingReason : contextualReason;
  context.report(node, ruleId, text, reason);
}

// `(text) => text` or `function (text) { return text; }`.
function isIdentityFunction(node: Node | undefined) {
  if (!node || !(ts.isArrowFunction(node) || ts.isFunctionExpression(node))) return false;
  const [parameter] = node.parameters;
  if (!parameter || !ts.isIdentifier(parameter.name)) return false;
  const name = parameter.name.text;
  const { body } = node;
  const [statement] = ts.isBlock(body) ? body.statements : [];
  const returned = ts.isBlock(body)
    ? body.statements.length === 1 && ts.isReturnStatement(statement)
      ? statement.expression
      : undefined
    : body;
  const value = unwrap(returned);
  return value !== undefined && ts.isIdentifier(value) && value.text === name;
}

function checkEjs(call: CallExpression | NewExpression, name: string, context: SecurityRuleContext) {
  if (!Object.hasOwn(ejsOptionIndex, name)) return;
  const options = objectLiteralOf(call.arguments?.[ejsOptionIndex[name]], context.checker);
  for (const optionName of ejsEscapeOptions) {
    const option = options && findProperty(options, optionName);
    if (option && isIdentityFunction(option.value)) report(option.property, context, message, identityEscapeReason);
  }
}

// A spread may override `compilerOptions` or `noEscape`, so either object must be fully literal.
function checkExpressHandlebars(call: CallExpression | NewExpression, name: string, context: SecurityRuleContext) {
  if (!expressHandlebarsFactories.has(name)) return;
  const options = objectLiteralOf(call.arguments?.[0], context.checker);
  if (!options || !isFullyLiteral(options)) return;
  const compilerOptions = findProperty(options, 'compilerOptions');
  const compiler = compilerOptions && objectLiteralOf(compilerOptions.value, context.checker);
  if (!compiler || !isFullyLiteral(compiler)) return;
  const option = findProperty(compiler, 'noEscape');
  if (option && isTrue(option.value)) report(option.property, context);
}

// liquidjs escapes nothing unless `outputEscape` is set to an escaper; an identity callback escapes
// nothing either. Options that are not a fully literal object may set it elsewhere, so they stay quiet.
function checkLiquid(call: CallExpression | NewExpression, name: string, context: SecurityRuleContext) {
  if (name !== 'Liquid' || !ts.isNewExpression(call)) return;
  const [argument] = call.arguments ?? [];
  let options: ObjectLiteralExpression | undefined;
  if (argument) {
    options = objectLiteralOf(argument, context.checker);
    if (!options || !isFullyLiteral(options)) return;
    const outputEscape = findProperty(options, 'outputEscape');
    if (outputEscape && !isIdentityFunction(outputEscape.value)) return;
  }
  report(options ?? call, context, liquidMessage, liquidReason);
}

function checkSetting(
  call: CallExpression | NewExpression,
  info: LibraryCall,
  name: string,
  context: SecurityRuleContext,
) {
  if (!info.module || !Object.hasOwn(escapeSettings, info.module)) return;
  const functions = escapeSettings[info.module];
  if (!Object.hasOwn(functions, name) || !call.arguments?.length) return;
  const [index, optionName, disables] = functions[name];
  // `nunjucks.configure(options)` or `nunjucks.configure(path, options)`: the options come last.
  const options = objectLiteralOf(call.arguments.at(index), context.checker);
  const option = options && findProperty(options, optionName);
  if (!option || !disables(option.value)) return;
  const plainText = info.module === 'handlebars' && !htmlRenderingContext.test(context.sourceFile.text);
  report(option.property, context, message, plainText ? plainTextHandlebarsReason : undefined);
}

function check(call: CallExpression | NewExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const calleeName = ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
  if (calleeName !== undefined && !escapeMethods.has(calleeName)) return;
  // `new Liquid()` with no options is the one call checked without arguments.
  const liquidConstructor =
    ts.isNewExpression(call) && (calleeName ?? (ts.isIdentifier(callee) && callee.text)) === 'Liquid';
  if (!call.arguments?.length && !liquidConstructor) return;
  const info = context.libraryCall(call);
  const name = info && (info.method ?? info.exported);
  if (!info?.module || !name) return;
  if (info.module === 'ejs') checkEjs(call, name, context);
  else if (info.module === 'express-handlebars') checkExpressHandlebars(call, name, context);
  else if (info.module === 'liquidjs') checkLiquid(call, name, context);
  else checkSetting(call, info, name, context);
}

// `Mustache.escape = (text) => text` turns escaping off for every Mustache render.
function checkAssignment(node: BinaryExpression, context: SecurityRuleContext) {
  if (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = unwrap(node.left);
  if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'escape') return;
  if (importedFrom(unwrap(target.expression), context.checker)?.module !== 'mustache') return;
  if (isIdentityFunction(unwrap(node.right))) report(node, context, message, identityEscapeReason);
}

export { check, checkAssignment };
