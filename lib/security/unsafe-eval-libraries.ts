// `vm-sandbox-escape` for npm packages sold as a "safe eval": safe-eval, notevil and static-eval.
// Each has public sandbox escapes, so evaluating anything but fixed text with them runs host code.
import { ts } from '../performance/engine/compiler.js';
import {
  constInitializer,
  importedMember,
  resolveDynamicImport,
  resolveRequiredModule,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { isReassigned } from './taint/guards.js';
import { fileMentions } from './auth-crypto/shared.js';
import type { CallExpression, Expression, Identifier, NewExpression, Node } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

// Module -> exports that evaluate their first argument. '*' and 'default' are the module function
// itself (`require('safe-eval')`, `import safeEval from 'safe-eval'`).
const evaluatorExports: Record<string, ReadonlySet<string>> = {
  'safe-eval': new Set(['*', 'default']),
  notevil: new Set(['*', 'default', 'eval']),
  'static-eval': new Set(['*', 'default']),
};
const moduleNames = Object.keys(evaluatorExports);

const maxAliasDepth = 4;

// `require('notevil').eval(code)`, `require('notevil')['eval']` and `(await import('notevil')).eval`:
// the shared resolver reads a module receiver only through a variable.
function requiredMember(callee: Expression, context: SecurityRuleContext) {
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const receiver = unwrapExpression(callee.expression);
  const owner = resolveRequiredModule(receiver, context.checker) ?? resolveDynamicImport(receiver);
  const member = staticMemberName(callee);
  return owner && member !== undefined ? { module: owner.module, exported: member } : undefined;
}

// The function an evaluation runs and its arguments: `f(code)`, `new f(code)`, `f.call(self, code)`
// or `f.apply(self, [code])`.
function invokedFunction(call: CallExpression | NewExpression) {
  const callee = unwrapExpression(call.expression);
  const args = call.arguments ?? [];
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(callee)) return { callee, args };
  const target = unwrapExpression(callee.expression);
  if (callee.name.text === 'call') return { callee: target, args: args.slice(1) };
  if (callee.name.text !== 'apply') return { callee, args };
  const list = args[1] && unwrapExpression(args[1]);
  if (!list || !ts.isArrayLiteralExpression(list) || list.elements.some(ts.isSpreadElement)) return;
  return { callee: target, args: list.elements };
}

function evaluatorModule(callee: Expression, context: SecurityRuleContext): string | undefined {
  const binding =
    importedMember(callee, context.checker) ??
    resolveRequiredModule(callee, context.checker) ??
    requiredMember(callee, context);
  if (!binding?.exported || !Object.hasOwn(evaluatorExports, binding.module)) return;
  return evaluatorExports[binding.module].has(binding.exported) ? binding.module : undefined;
}

function constValue(expression: Expression, context: SecurityRuleContext): Expression | undefined {
  return ts.isIdentifier(expression) ? constInitializer(expression, context.checker) : undefined;
}

function variableDeclaration(binding: Node | undefined) {
  let declaration = binding;
  while (declaration && ts.isBindingElement(declaration) && !declaration.dotDotDotToken)
    declaration = declaration.parent.parent;
  return declaration && ts.isVariableDeclaration(declaration) ? declaration : undefined;
}

// The value a local holds: a `const`, a `let` or `var` never assigned again, or the object a
// destructured name reads from (`const { body } = parse(source)`).
function localValue(identifier: Identifier, context: SecurityRuleContext): Expression | undefined {
  const symbol = context.checker.getSymbolAtLocation(identifier);
  const declaration = variableDeclaration(symbol?.valueDeclaration);
  if (!symbol || !declaration?.initializer) return;
  const constant = (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
  if (!constant) {
    const hasOtherInitializer = symbol.declarations?.some((binding) => {
      const other = variableDeclaration(binding);
      return other !== declaration && !!other?.initializer;
    });
    const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    if (hasOtherInitializer || !scope || isReassigned(scope, symbol, context.checker)) return;
  }
  return unwrapExpression(declaration.initializer);
}

// Literals, no-substitution templates and `+` joins of them, directly or through `const`s.
function isFixedText(code: Expression, context: SecurityRuleContext, depth = 0): boolean {
  if (ts.isStringLiteralLike(code)) return true;
  if (depth >= maxAliasDepth) return false;
  if (ts.isBinaryExpression(code) && code.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return (
      isFixedText(unwrapExpression(code.left), context, depth + 1) &&
      isFixedText(unwrapExpression(code.right), context, depth + 1)
    );
  const initializer = constValue(code, context);
  return !!initializer && isFixedText(initializer, context, depth + 1);
}

// static-eval takes `parse(source).body[0].expression`. Taint stops at the parser call, so the
// parser's input stands for the AST. Locals, destructuring and member reads are followed on the way.
function parserInput(ast: Expression, context: SecurityRuleContext): Expression | undefined {
  let current: Expression | undefined = unwrapExpression(ast);
  for (let aliases = 0; current && aliases <= maxAliasDepth;) {
    if (ts.isCallExpression(current)) return current.arguments[0];
    if (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current))
      current = unwrapExpression(current.expression);
    else {
      current = ts.isIdentifier(current) ? localValue(current, context) : undefined;
      aliases++;
    }
  }
  return undefined;
}

function checkUnsafeEvalLibraryCall(call: CallExpression | NewExpression, context: SecurityRuleContext): void {
  // Avoid resolving bindings in files that cannot import one of these packages. The answer is cached
  // per file: scanning the whole text on every call made this check quadratic in large files.
  if (!fileMentions(context.sourceFile, moduleNames)) return;
  const invoked = invokedFunction(call);
  const library = invoked && evaluatorModule(invoked.callee, context);
  const [codeArgument, scopeArgument] = invoked?.args ?? [];
  if (!library || !codeArgument || ts.isSpreadElement(codeArgument)) return;
  const code = unwrapExpression(codeArgument);
  const source = library === 'static-eval' ? parserInput(codeArgument, context) : undefined;
  const trace =
    context.taint.trace(codeArgument, 'code') ??
    (source && context.taint.trace(source, 'code')) ??
    // static-eval's variables are values the AST may read, not code it runs.
    (scopeArgument && library !== 'static-eval' ? context.taint.trace(scopeArgument, 'code') : undefined);
  // static-eval takes a parsed AST and is meant for build-time code, so only request data counts.
  if (!trace && (library === 'static-eval' || isFixedText(code, context))) return;

  context.report(
    call,
    'vm-sandbox-escape',
    `\`${library}\` is not a sandbox: it has public escapes that run host code. Parse the input as data, or run it in \`isolated-vm\` or an OS-level sandbox.`,
    trace
      ? undefined
      : 'The analysis could not trace the evaluated code to an untrusted source. Verify who supplies it.',
    trace ? { taint: trace } : undefined,
  );
}

export { checkUnsafeEvalLibraryCall };
