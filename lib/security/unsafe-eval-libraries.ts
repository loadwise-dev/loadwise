// `vm-sandbox-escape` for npm packages sold as a "safe eval": safe-eval, notevil and static-eval.
// Each has public sandbox escapes, so evaluating anything but fixed text with them runs host code.
import { ts } from '../performance/engine/compiler.js';
import {
  constInitializer,
  importedMember,
  resolveRequiredModule,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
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

const maxAliasDepth = 4;

// `require('notevil').eval(code)`: the shared resolver reads a `require(...)` receiver only through a variable.
function requiredMember(callee: Expression, context: SecurityRuleContext) {
  if (!ts.isPropertyAccessExpression(callee)) return;
  const owner = resolveRequiredModule(unwrapExpression(callee.expression), context.checker);
  return owner && { module: owner.module, exported: callee.name.text };
}

function evaluatorModule(call: CallExpression, context: SecurityRuleContext): string | undefined {
  const callee = unwrapExpression(call.expression);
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
// parser's input stands for the AST. `const` aliases and member reads are followed on the way.
function parserInput(ast: Expression, context: SecurityRuleContext): Expression | undefined {
  let current: Expression | undefined = unwrapExpression(ast);
  for (let aliases = 0; current && aliases <= maxAliasDepth;) {
    if (ts.isCallExpression(current)) return current.arguments[0];
    if (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current))
      current = unwrapExpression(current.expression);
    else {
      current = constValue(current, context);
      aliases++;
    }
  }
  return undefined;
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
