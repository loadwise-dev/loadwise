// open-redirect targets of SvelteKit, h3/Nitro, Next's `permanentRedirect` and AdonisJS's redirect
// builder.
import { ts } from '../../performance/engine/compiler.js';
import { importedMember, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { declaredTypeImport, importedFrom } from '../bindings.js';
import { strip } from './shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter, ModuleBinding } from '../../shared/types.js';

// Imported redirect functions and the position of their target argument.
const redirectExports: Record<string, Record<string, number>> = {
  '@sveltejs/kit': { redirect: 1 },
  'next/navigation': { permanentRedirect: 0 },
  // `sendRedirect(event, url)` on h3 1.x and Nitro; `redirect(url)` on h3 2.x.
  h3: { sendRedirect: 1, redirect: 0 },
  nitropack: { sendRedirect: 1 },
  'nitropack/runtime': { sendRedirect: 1 },
  // Nuxt's explicit form of its auto-imports.
  '#imports': { sendRedirect: 1 },
};
// AdonisJS `Redirect` builder methods that return the builder.
const redirectMembers = new Set(Object.values(redirectExports).flatMap(Object.keys));
const adonisBuilderMethods = new Set(['withQs', 'clearQs', 'status']);
// The AdonisJS HTTP context type of each module that exports one (v6+, and v5's IoC alias).
const adonisContextTypes: Record<string, string> = {
  '@adonisjs/core/http': 'HttpContext',
  '@adonisjs/http-server': 'HttpContext',
  '@ioc:Adonis/Core/HttpContext': 'HttpContextContract',
};

function isAdonisContextType(binding: ModuleBinding | undefined): boolean {
  return binding !== undefined && adonisContextTypes[binding.module] === binding.exported;
}

// `response` destructured from a parameter typed as the AdonisJS context, or `ctx.response`.
function isAdonisResponse(receiver: Expression, checker: CheckerAdapter): boolean {
  const node = strip(receiver);
  if (ts.isPropertyAccessExpression(node))
    return node.name.text === 'response' && isAdonisContextType(declaredTypeImport(node.expression, checker));
  if (!ts.isIdentifier(node)) return false;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isBindingElement(declaration)) return false;
  const key = declaration.propertyName ?? declaration.name;
  const parameter = declaration.parent.parent;
  const type = ts.isParameter(parameter) ? parameter.type : undefined;
  return (
    ts.isIdentifier(key) &&
    key.text === 'response' &&
    type !== undefined &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    isAdonisContextType(importedFrom(type.typeName, checker))
  );
}

function importedRedirectTarget(callee: Expression, call: CallExpression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(callee) && !redirectMembers.has(staticMemberName(callee) ?? '')) return;
  const binding = importedMember(callee, checker);
  const position = binding?.exported && redirectExports[binding.module]?.[binding.exported];
  return typeof position === 'number' ? call.arguments[position] : undefined;
}

// `response.redirect().toPath(url)` and `response.redirect().withQs().toPath(url)`.
function adonisPathTarget(callee: Expression, call: CallExpression, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'toPath') return;
  let builder = strip(callee.expression);
  while (
    ts.isCallExpression(builder) &&
    ts.isPropertyAccessExpression(builder.expression) &&
    adonisBuilderMethods.has(builder.expression.name.text)
  )
    builder = strip(builder.expression.expression);
  const isRedirectBuilder =
    ts.isCallExpression(builder) &&
    builder.arguments.length === 0 &&
    ts.isPropertyAccessExpression(builder.expression) &&
    builder.expression.name.text === 'redirect' &&
    isAdonisResponse(builder.expression.expression, checker);
  return isRedirectBuilder ? call.arguments[0] : undefined;
}

function frameworkRedirectTarget(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const callee = strip(call.expression);
  return importedRedirectTarget(callee, call, checker) ?? adonisPathTarget(callee, call, checker);
}

export { frameworkRedirectTarget };
