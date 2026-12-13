// superagent agents (`superagent.agent()`), which keep cookies and defaults across the requests made
// on them, and the literal counts superagent's `.retry(n)` and `.redirects(n)` take.
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../../security/auth-crypto/shared.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const SUPERAGENT = 'superagent';
const requestMethods = new Set(['get', 'post', 'put', 'patch', 'del', 'delete', 'head', 'options']);
const namespaceExports = new Set(['default', '*']);

// `superagent.agent()`, or `agent()` imported from superagent.
function isAgentCreation(expression: Expression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee)) {
    const binding = resolveImportedBinding(callee, checker);
    return binding?.module === SUPERAGENT && binding.exported === 'agent';
  }
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'agent') return false;
  const binding = resolveImportedBinding(unwrapExpression(callee.expression), checker);
  return binding?.module === SUPERAGENT && namespaceExports.has(binding.exported ?? '');
}

// The defaults chained onto an agent where it is created, `superagent.agent().redirects(0)`, or
// undefined when the expression is not an agent.
function chainedDefaults(expression: Expression, checker: CheckerAdapter): string[] | undefined {
  const defaults: string[] = [];
  let current = unwrapExpression(expression);
  while (!isAgentCreation(current, checker)) {
    if (!ts.isCallExpression(current)) return;
    const callee = unwrapExpression(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) return;
    defaults.push(callee.name.text);
    current = unwrapExpression(callee.expression);
  }
  return defaults;
}

function calledMember(use: Node): string | undefined {
  const access = use.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== use) return;
  const call = access.parent;
  return ts.isCallExpression(call) && call.expression === access ? access.name.text : undefined;
}

interface AgentDefaults {
  methods: string[];
  exported: boolean;
}

// The defaults set on the agent a request is made on, for `superagent.agent().get(url)` or `agent.get(url)`
// with `const agent = superagent.agent()`. Undefined when the call is no agent request, or when the
// agent is used in a way that could set defaults the rule cannot see.
function superagentAgentDefaults(call: CallExpression, checker: CheckerAdapter): AgentDefaults | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  if (!requestMethods.has(staticMemberName(callee) ?? '')) return;
  const receiver = unwrapExpression(callee.expression);
  if (!ts.isIdentifier(receiver)) {
    const methods = chainedDefaults(receiver, checker);
    return methods && { methods, exported: false };
  }
  const initializer = constInitializer(receiver, checker);
  const defaults = initializer && chainedDefaults(initializer, checker);
  const declaration = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!defaults || !declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  for (const use of referencesOf(declaration.name, declaration.getSourceFile(), checker)) {
    const member = calledMember(use);
    if (member === undefined) return;
    if (!requestMethods.has(member)) defaults.push(member);
  }
  const exported = (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
  return { methods: defaults, exported };
}

// The value of a numeric literal count, read directly or through a `const`.
function literalCount(expression: Expression | undefined, checker: CheckerAdapter): number | undefined {
  let value = expression && unwrapExpression(expression);
  if (value && ts.isIdentifier(value)) value = constInitializer(value, checker);
  value = value && unwrapExpression(value);
  return value && ts.isNumericLiteral(value) ? Number(value.text.replaceAll('_', '')) : undefined;
}

export { literalCount, superagentAgentDefaults };
