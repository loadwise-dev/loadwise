import { ts } from '../../shared/analysis/compiler.js';
import type { Expression, Identifier, Node, SourceFile } from 'typescript';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type BindingIndex = Map<string, Identifier | undefined>;
const bindingsByFile = new WeakMap<SourceFile, BindingIndex>();

// A name declared in more than one scope is ambiguous without a checker. Skip it rather than
// mistaking a shadowed parameter, import, or local for a Fastify binding.
function bindingsOf(file: SourceFile): BindingIndex {
  const cached = bindingsByFile.get(file);
  if (cached) return cached;
  const bindings: BindingIndex = new Map();
  function visit(node: Node): void {
    if (ts.isIdentifier(node) && isDeclarationName(node)) {
      bindings.set(node.text, bindings.has(node.text) ? undefined : node);
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  bindingsByFile.set(file, bindings);
  return bindings;
}

function isDeclarationName(node: Identifier): boolean {
  const parent = node.parent;
  return (
    'name' in parent &&
    parent.name === node &&
    (ts.isVariableDeclaration(parent) ||
      ts.isBindingElement(parent) ||
      ts.isParameter(parent) ||
      ts.isImportClause(parent) ||
      ts.isImportSpecifier(parent) ||
      ts.isNamespaceImport(parent) ||
      ts.isImportEqualsDeclaration(parent) ||
      ts.isClassLike(parent) ||
      ts.isFunctionLike(parent) ||
      ts.isEnumDeclaration(parent) ||
      ts.isModuleDeclaration(parent))
  );
}

function importedFastifyFactory(name: Identifier): boolean {
  const binding = name.parent;
  if (ts.isImportClause(binding)) {
    const { moduleSpecifier } = binding.parent;
    return !binding.isTypeOnly && ts.isStringLiteralLike(moduleSpecifier) && moduleSpecifier.text === 'fastify';
  }
  if (!ts.isImportSpecifier(binding) || binding.isTypeOnly) return false;
  const clause = binding.parent.parent;
  const { moduleSpecifier } = clause.parent;
  const imported = (binding.propertyName ?? binding.name).text;
  return (
    !clause.isTypeOnly &&
    (imported === 'default' || imported === 'fastify') &&
    ts.isStringLiteralLike(moduleSpecifier) &&
    moduleSpecifier.text === 'fastify'
  );
}

function isFastifyRequire(expression: Expression, bindings: BindingIndex): boolean {
  if (!ts.isCallExpression(expression)) return false;
  const { expression: callee, arguments: args } = expression;
  const [module] = args;
  return (
    ts.isIdentifier(callee) &&
    callee.text === 'require' &&
    !bindings.has('require') &&
    args.length === 1 &&
    ts.isStringLiteralLike(module) &&
    module.text === 'fastify'
  );
}

function constantInitializer(identifier: Identifier, bindings: BindingIndex): Expression | undefined {
  const declaration = bindings.get(identifier.text)?.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  return ts.skipOuterExpressions(declaration.initializer);
}

function createsFastifyInstance(expression: Expression, bindings: BindingIndex): boolean {
  if (!ts.isCallExpression(expression)) return false;
  const factory = ts.skipOuterExpressions(expression.expression);
  if (isFastifyRequire(factory, bindings)) return true;
  if (!ts.isIdentifier(factory)) return false;
  const binding = bindings.get(factory.text);
  if (binding && importedFastifyFactory(binding)) return true;
  const initializer = constantInitializer(factory, bindings);
  return initializer !== undefined && isFastifyRequire(initializer, bindings);
}

export function isProvenFastifyReceiver(expression: Expression): boolean {
  const receiver = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(receiver) && !ts.isCallExpression(receiver)) return false;
  const bindings = bindingsOf(receiver.getSourceFile());
  const value = ts.isIdentifier(receiver) ? constantInitializer(receiver, bindings) : receiver;
  if (!value || !ts.isCallExpression(value)) return false;
  const method = ts.skipOuterExpressions(value.expression);
  if (ts.isPropertyAccessExpression(method) && method.name.text === 'withTypeProvider') {
    // Fastify returns the same server. Calling through an alias could invoke a replacement method.
    return (
      value.arguments.length === 0 &&
      !ts.isOptionalChain(value) &&
      createsFastifyInstance(ts.skipOuterExpressions(method.expression), bindings)
    );
  }
  return createsFastifyInstance(value, bindings);
}
