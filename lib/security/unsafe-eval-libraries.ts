// `vm-sandbox-escape` for npm packages sold as a "safe eval": safe-eval, notevil and static-eval.
// Each has public sandbox escapes, so evaluating anything but fixed text with them runs host code.
import { ts } from '../performance/engine/compiler.js';
import { importedMember, resolveRequiredModule, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { constantDeclaration } from './request-forgery/shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

// Module -> exports that evaluate their first argument. '*' and 'default' are the module function
// itself (`require('safe-eval')`, `import safeEval from 'safe-eval'`).
const evaluatorExports: Record<string, ReadonlySet<string>> = {
  'safe-eval': new Set(['*', 'default']),
  notevil: new Set(['*', 'default', 'eval']),
  'static-eval': new Set(['*', 'default']),
};
const moduleNamePattern = /safe-eval|notevil|static-eval/;

function evaluatorModule(call: CallExpression, context: SecurityRuleContext): string | undefined {
  const callee = unwrapExpression(call.expression);
  const binding = importedMember(callee, context.checker) ?? resolveRequiredModule(callee, context.checker);
  if (!binding?.exported || !Object.hasOwn(evaluatorExports, binding.module)) return;
  return evaluatorExports[binding.module].has(binding.exported) ? binding.module : undefined;
}

function isFixedText(code: Expression, context: SecurityRuleContext): boolean {
  if (ts.isStringLiteralLike(code)) return true;
  if (!ts.isIdentifier(code)) return false;
  const initializer = constantDeclaration(code, context.checker)?.initializer;
  return !!initializer && ts.isStringLiteralLike(unwrapExpression(initializer));
}

// static-eval takes `parse(source).body[0].expression`. Taint stops at the parser call, so the
// parser's input stands for the AST.
function parserInput(ast: Expression, context: SecurityRuleContext): Expression | undefined {
  let current: Expression | undefined = unwrapExpression(ast);
  if (ts.isIdentifier(current)) current = unwrapExpression(constantDeclaration(current, context.checker)?.initializer);
  while (current && (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)))
    current = unwrapExpression(current.expression);
  return current && ts.isCallExpression(current) ? current.arguments[0] : undefined;
}

function checkUnsafeEvalLibraryCall(call: CallExpression, context: SecurityRuleContext): void {
  // Avoid resolving bindings in files that cannot import one of these packages.
  if (!moduleNamePattern.test(context.sourceFile.text)) return;
  const library = evaluatorModule(call, context);
  const [codeArgument, scopeArgument] = call.arguments;
  if (!library || !codeArgument) return;
  const code = unwrapExpression(codeArgument);
  const source = library === 'static-eval' ? parserInput(codeArgument, context) : undefined;
  const trace =
    context.taint.trace(codeArgument, 'code') ??
    (source && context.taint.trace(source, 'code')) ??
    (scopeArgument && context.taint.trace(scopeArgument, 'code'));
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
