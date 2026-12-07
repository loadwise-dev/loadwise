// `code-injection`: request data evaluated as JavaScript or loaded as a module.
// `template-injection`: request data compiled as a server-side template, whose expressions run with
// the server's privileges.
// `insecure-deserialization`: request data revived by a serializer that rebuilds functions from it.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { reportTraced, isGlobalName, calledExport, initializerOf, positionalArguments } from './shared.js';
import type { CallExpression, Expression, NewExpression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const evaluatingGlobals = new Set(['eval', 'Function', 'setTimeout', 'setInterval', 'require']);
const globalObjects = ['globalThis', 'window', 'global', 'self'];
const vmFunctions = new Set(['runInNewContext', 'runInContext', 'runInThisContext', 'compileFunction', 'Script']);
const parameterEvaluators = new Set(['eval', 'Function']);
const parameterReason =
  'Contextual: the evaluated text comes from a function parameter; confirm callers never pass untrusted input.';
// Module -> exports whose first argument is template text.
const templateCompilers: Record<string, ReadonlySet<string>> = {
  ejs: new Set(['render', 'compile']),
  pug: new Set(['render', 'compile']),
  handlebars: new Set(['compile', 'precompile']),
  nunjucks: new Set(['renderString', 'compile']),
  mustache: new Set(['render']),
  lodash: new Set(['template']),
  'lodash.template': new Set(['default']),
  'lodash/template': new Set(['default']),
  underscore: new Set(['template']),
  dot: new Set(['template', 'compile']),
  // eta 3 instance methods; `render` takes a template name there, not template text.
  eta: new Set(['renderString', 'renderStringAsync', 'compile']),
  // Liquid cannot run JavaScript, but a caller-written template can read any value in scope.
  liquidjs: new Set(['parse', 'parseAndRender', 'parseAndRenderSync']),
};
const templateMethodNames = new Set([
  'render',
  'compile',
  'precompile',
  'renderString',
  'renderStringAsync',
  'template',
  'default',
  'parse',
  'parseAndRender',
  'parseAndRenderSync',
]);
// Module -> exports that evaluate function source found in their input, so a crafted payload runs
// code while it is parsed (node-serialize's `_$$ND_FUNC$$_` IIFE, for one).
const functionRevivers: Record<string, ReadonlySet<string>> = {
  'node-serialize': new Set(['unserialize']),
  'serialize-to-js': new Set(['deserialize']),
  funcster: new Set(['deepDeserialize']),
};
const reviverMethodNames = new Set(['unserialize', 'deserialize', 'deepDeserialize']);

function codeMessage(label: string) {
  return `\`${label}\` is evaluated as code here. Parse the input as data (\`JSON.parse\`, a schema) or map it to a fixed set of functions.`;
}

function deserializationMessage(label: string) {
  return `\`${label}\` is deserialized by a library that can rebuild and run functions from it. Parse it with \`JSON.parse\` or a schema instead.`;
}

function templateMessage(label: string) {
  return `\`${label}\` is compiled as a template, which lets a caller run template code on the server. Keep templates fixed and pass input only as data.`;
}

// `const run = eval;` makes `run(...)` an evaluator call, also through `const again = run`. The
// visited identifiers stop a cycle.
function resolveAlias(callee: Expression, context: SecurityRuleContext, visited = new Set<Node>()): Expression {
  if (!ts.isIdentifier(callee) || visited.has(callee)) return callee;
  visited.add(callee);
  const initializer = initializerOf(callee, context.checker);
  return initializer && ts.isIdentifier(initializer) ? resolveAlias(initializer, context, visited) : callee;
}

// The function a call invokes: `(0, eval)` calls `eval`.
function calledFunction(callee: Expression): Expression {
  const value = unwrapExpression(callee);
  return ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.CommaToken
    ? calledFunction(value.right)
    : value;
}

// 'eval' for `eval`, `globalThis.eval` and `window['eval']`, unless a local binding shadows the name
// or the global object.
function globalFunctionName(callee: Expression, names: ReadonlySet<string>, checker: CheckerAdapter) {
  if (isGlobalName(callee, names, checker)) return callee.text;
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const name = staticMemberName(callee);
  const owner = unwrapExpression(callee.expression);
  if (name === undefined || !names.has(name)) return;
  return globalObjects.some((global) => isUnshadowedGlobal(owner, global, checker)) ? name : undefined;
}

// The arguments evaluated as code by this call or `new` expression.
function codeInputs(node: CallExpression | NewExpression, context: SecurityRuleContext): (Expression | undefined)[] {
  if (!node.arguments?.length) return [];
  const callee = calledFunction(node.expression);
  const evaluator = resolveAlias(callee, context);
  if (ts.isCallExpression(node) && callee.kind === ts.SyntaxKind.ImportKeyword) return [node.arguments[0]];
  // `eval(...['1', extra])` evaluates only the first element.
  const args = positionalArguments(node.arguments);
  const globalName = globalFunctionName(evaluator, evaluatingGlobals, context.checker);
  if (globalName !== undefined) {
    if (globalName === 'Function') return args;
    if (ts.isNewExpression(node)) return [];
    const [first] = args;
    // A function passed to a timer is not evaluated as text.
    return first && !ts.isFunctionLike(first) ? [first] : [];
  }
  if (ts.isPropertyAccessExpression(callee) && !vmFunctions.has(callee.name.text)) return [];
  const library = context.libraryCall(node);
  const name = calledExport(library);
  if (library?.module === 'vm' && name !== undefined && vmFunctions.has(name)) return [args[0]];
  return [];
}

function templateInput(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length) return undefined;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !templateMethodNames.has(callee.name.text)) return undefined;
  const library = context.libraryCall(call);
  const compiler = library?.module === undefined ? undefined : templateCompilers[library.module];
  const name = calledExport(library);
  return name !== undefined && compiler?.has(name) ? call.arguments[0] : undefined;
}

function revivedInput(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length) return undefined;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !reviverMethodNames.has(callee.name.text)) return undefined;
  const library = context.libraryCall(call);
  const revivers = library?.module === undefined ? undefined : functionRevivers[library.module];
  const name = calledExport(library);
  return name !== undefined && revivers?.has(name) ? call.arguments[0] : undefined;
}

// Whether any identifier in `expression` is a function parameter, such as the value of a
// `JSON.parse` reviver.
function derivesFromParameter(expression: Expression, checker: CheckerAdapter) {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isIdentifier(node)) {
      const declarations = checker.getSymbolAtLocation(node)?.declarations ?? [];
      found = declarations.some((declaration) => ts.isParameter(declaration));
    }
    ts.forEachChild(node, visit);
  })(expression);
  return found;
}

// `eval`, `Function` and the vm functions only: a parameter reaching `require`, `import` or a timer
// is a common idiom.
function isEvaluatorCall(node: CallExpression | NewExpression, context: SecurityRuleContext) {
  const callee = resolveAlias(calledFunction(node.expression), context);
  if (globalFunctionName(callee, parameterEvaluators, context.checker) !== undefined) return true;
  return context.libraryCall(node) !== undefined;
}

function checkCode(node: CallExpression | NewExpression, context: SecurityRuleContext) {
  for (const argument of codeInputs(node, context)) {
    // `new Function(...parts)` evaluates whatever the spread supplies.
    const input = argument && ts.isSpreadElement(argument) ? argument.expression : argument;
    if (!input || ts.isStringLiteralLike(input)) continue;
    const trace = context.taint.trace(input, 'code');
    if (trace) reportTraced(context, input, 'code-injection', codeMessage(trace.label), trace);
    else if (isEvaluatorCall(node, context) && derivesFromParameter(input, context.checker))
      reportTraced(context, input, 'code-injection', codeMessage(input.getText()), undefined, parameterReason);
  }
}

function checkTemplate(call: CallExpression, context: SecurityRuleContext) {
  const input = templateInput(call, context);
  if (!input || ts.isStringLiteralLike(input)) return;
  const trace = context.taint.trace(input, 'template');
  if (trace) reportTraced(context, input, 'template-injection', templateMessage(trace.label), trace);
}

function checkDeserialization(call: CallExpression, context: SecurityRuleContext) {
  const input = revivedInput(call, context);
  if (!input || ts.isStringLiteralLike(input) || ts.isSpreadElement(input)) return;
  const trace = context.taint.trace(input, 'code');
  if (trace) reportTraced(context, input, 'insecure-deserialization', deserializationMessage(trace.label), trace);
}

export { checkCode, checkDeserialization, checkTemplate };
