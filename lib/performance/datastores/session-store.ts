import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, isEffectivelySet, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../security/bindings.js';
import { walkNodes } from '../../reliability/walk.js';
import { checkFrameworkSessionStore } from './session-store-frameworks.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  VariableDeclaration,
} from 'typescript';
import type { PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';

const RULE_ID = 'session-memory-store';
const EXPRESS_SESSION = 'express-session';
const FASTIFY_SESSION = '@fastify/session';
const MESSAGE =
  'This session middleware uses an in-process store, so sessions live in process memory: the default store leaks memory, loses every session on restart and cannot share sessions across instances. Pass a shared store such as connect-redis or connect-pg-simple.';

function stringLiteralText(specifier: Expression): string | undefined {
  return ts.isStringLiteral(specifier) ? specifier.text : undefined;
}

function requiredModule(initializer: Expression | undefined): string | undefined {
  if (!initializer) return;
  const call = ts.skipOuterExpressions(initializer);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.expression.text !== 'require') return;
  const [argument] = call.arguments;
  return argument && ts.isStringLiteralLike(argument) ? argument.text : undefined;
}

function moduleOfDeclaration(declaration: Node): string | undefined {
  if (ts.isImportClause(declaration)) return stringLiteralText(declaration.parent.moduleSpecifier);
  if (ts.isImportSpecifier(declaration)) return stringLiteralText(declaration.parent.parent.parent.moduleSpecifier);
  if (ts.isNamespaceImport(declaration)) return stringLiteralText(declaration.parent.parent.moduleSpecifier);
  if (ts.isVariableDeclaration(declaration)) return requiredModule(declaration.initializer);
  if (ts.isImportEqualsDeclaration(declaration) && ts.isExternalModuleReference(declaration.moduleReference)) {
    return stringLiteralText(declaration.moduleReference.expression);
  }
}

// The module a plain identifier was imported or required from, found syntactically so it works
// without type packages.
function importedModuleOf(identifier: Expression, context: PerformanceRuleContext): string | undefined {
  if (!ts.isIdentifier(identifier)) return;
  const declaration = context.checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  return declaration && moduleOfDeclaration(declaration);
}

function isExportedDeclaration(declaration: VariableDeclaration): boolean {
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) && (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0
  );
}

// A shorthand property `{ opts }` resolves to the property symbol, so look up the value it reads.
function referencedSymbol(identifier: Identifier, context: PerformanceRuleContext) {
  return ts.isShorthandPropertyAssignment(identifier.parent) && identifier.parent.name === identifier
    ? context.checker.getShorthandAssignmentValueSymbol(identifier.parent)
    : context.checker.getSymbolAtLocation(identifier);
}

// Any reference besides the middleware argument, or exporting the object, could write
// `options.store` or hand the object to code that does, so the initializer no longer proves what
// the middleware receives.
function hasOtherReferences(
  reference: Identifier,
  declaration: VariableDeclaration,
  context: PerformanceRuleContext,
): boolean {
  if (isExportedDeclaration(declaration)) return true;
  const symbol = context.checker.getSymbolAtLocation(reference);
  let found = false;
  const visit = (node: Node): void => {
    if (found) return;
    if (
      ts.isIdentifier(node) &&
      node !== reference &&
      node !== declaration.name &&
      node.text === reference.text &&
      (ts.isExportSpecifier(node.parent) || referencedSymbol(node, context) === symbol)
    ) {
      found = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(reference.getSourceFile());
  return found;
}

function hasPrototypeProperty(object: ObjectLiteralExpression): boolean {
  return object.properties.some(
    (property) =>
      property.name !== undefined &&
      (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
      property.name.text === '__proto__',
  );
}

function resolveObjectLiteral(
  expression: Expression,
  context: PerformanceRuleContext,
): ObjectLiteralExpression | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const declaration = context.checker.getSymbolAtLocation(value)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  if (!(declaration.parent.flags & ts.NodeFlags.Const)) return;
  if (hasOtherReferences(value, declaration, context)) return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  return ts.isObjectLiteralExpression(initializer) ? initializer : undefined;
}

const OBJECT_WRITERS = new Set(['assign', 'defineProperty', 'defineProperties']);

// `Object.assign(session, ...)` or `Object.defineProperty(session, ...)` can replace a member in bulk.
function isBulkWriteTo(
  node: CallExpression,
  targets: ReadonlySet<SymbolAdapter | undefined>,
  context: PerformanceRuleContext,
): boolean {
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || !OBJECT_WRITERS.has(callee.name.text)) return false;
  const [destination] = node.arguments;
  if (!destination) return false;
  const written = ts.skipOuterExpressions(destination);
  return ts.isIdentifier(written) && targets.has(context.checker.getSymbolAtLocation(written));
}

// `const alias = session` makes `alias.MemoryStore = ...` rewrite the same export.
function withAliases(
  target: SymbolAdapter | undefined,
  sourceFile: Node,
  context: PerformanceRuleContext,
): Set<SymbolAdapter | undefined> {
  const targets = new Set<SymbolAdapter | undefined>([target]);
  const declarations: Array<{ name: Identifier; source: Expression }> = [];
  walkNodes(sourceFile, (node) => {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      declarations.push({ name: node.name, source: ts.skipOuterExpressions(node.initializer) });
    }
    return false;
  });
  let grew = true;
  while (grew) {
    grew = false;
    for (const { name, source } of declarations) {
      const alias = context.checker.getSymbolAtLocation(name);
      if (!ts.isIdentifier(source) || targets.has(alias)) continue;
      if (!targets.has(context.checker.getSymbolAtLocation(source))) continue;
      targets.add(alias);
      grew = true;
    }
  }
  return targets;
}

// A write to `session.MemoryStore`, or to an alias of `session`, anywhere in the file, including
// inside a function that may run first, means the constructor no longer has to be the in-process
// store.
function isMemoryStoreRewritten(receiver: Expression, context: PerformanceRuleContext): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const targets = withAliases(context.checker.getSymbolAtLocation(receiver), receiver.getSourceFile(), context);
  let rewritten = false;
  walkNodes(receiver.getSourceFile(), (node) => {
    if (ts.isCallExpression(node)) {
      rewritten = isBulkWriteTo(node, targets, context);
    } else if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
      const member = staticMemberName(node);
      const base = ts.skipOuterExpressions(node.expression);
      rewritten =
        (member === undefined || member === 'MemoryStore') &&
        ts.isIdentifier(base) &&
        targets.has(context.checker.getSymbolAtLocation(base)) &&
        ts.isAssignmentTarget(node);
    }
    return rewritten;
  });
  return rewritten;
}

// `(binding as any) = value` writes the binding through a type-only wrapper.
function outsideTypeWrappers(node: Node): Node {
  let outer = node;
  while (
    outer.parent &&
    (ts.isAsExpression(outer.parent) ||
      ts.isSatisfiesExpression(outer.parent) ||
      ts.isTypeAssertionExpression(outer.parent))
  ) {
    outer = outer.parent;
  }
  return outer;
}

// An imported or destructured `MemoryStore` binding that the file assigns to anywhere, including
// inside a function, may no longer be the express-session class.
function isBindingReassigned(identifier: Expression, context: PerformanceRuleContext): boolean {
  if (!ts.isIdentifier(identifier)) return false;
  const target = referencedSymbol(identifier, context);
  let reassigned = false;
  walkNodes(identifier.getSourceFile(), (node) => {
    reassigned =
      ts.isIdentifier(node) &&
      node.text === identifier.text &&
      ts.isAssignmentTarget(outsideTypeWrappers(node)) &&
      referencedSymbol(node, context) === target;
    return reassigned;
  });
  return reassigned;
}

// An explicit `new MemoryStore()` from express-session is the default in-process store.
function isExpressMemoryStore(value: Expression, context: PerformanceRuleContext): boolean {
  const created = ts.skipOuterExpressions(value);
  if (!ts.isNewExpression(created)) return false;
  const constructor = ts.skipOuterExpressions(created.expression);
  const isMember = ts.isPropertyAccessExpression(constructor);
  const binding = importedFrom(isMember ? constructor.expression : constructor, context.checker);
  if (binding?.module !== EXPRESS_SESSION) return false;
  if (!isMember) return binding.exported === 'MemoryStore' && !isBindingReassigned(constructor, context);
  return (
    constructor.name.text === 'MemoryStore' &&
    (binding.exported === '*' || binding.exported === 'default') &&
    !isMemoryStoreRewritten(ts.skipOuterExpressions(constructor.expression), context)
  );
}

// Only a store that is statically absent, or an explicit MemoryStore, is certain to use memory; a
// spread whose source cannot be resolved may carry a store.
function hasNoStore(optionsArgument: Expression, context: PerformanceRuleContext): boolean {
  const options = resolveObjectLiteral(optionsArgument, context);
  if (!options) return false;
  // A literal `__proto__` can supply an inherited store that own-property analysis cannot see.
  if (hasPrototypeProperty(options)) return false;
  // A getter runs when the middleware reads the option and can reassign `this.store`.
  if (options.properties.some(ts.isGetAccessorDeclaration)) return false;
  if (isEffectivelySet(options, 'store', context.checker) === false) return true;
  const store = effectiveProperty(options, 'store');
  if (!store || store === 'unknown' || !ts.isPropertyAssignment(store)) return false;
  return isExpressMemoryStore(store.initializer, context);
}

function isExpressSession(node: CallExpression, context: PerformanceRuleContext): boolean {
  return importedModuleOf(ts.skipOuterExpressions(node.expression), context) === EXPRESS_SESSION;
}

function isFastifySessionRegistration(node: CallExpression, context: PerformanceRuleContext): boolean {
  const callee = node.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'register') return false;
  const [plugin] = node.arguments;
  return plugin !== undefined && importedModuleOf(ts.skipOuterExpressions(plugin), context) === FASTIFY_SESSION;
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  checkFrameworkSessionStore(node, context);
  const express = isExpressSession(node, context);
  if (!express && !isFastifySessionRegistration(node, context)) return;
  // express-session takes its options first; a fastify plugin takes them second.
  const optionsArgument = express ? node.arguments[0] : node.arguments[1];
  // `session()` with no options is rejected by express-session at runtime; fastify needs a secret,
  // so skip both.
  if (!optionsArgument) return;
  if (!hasNoStore(optionsArgument, context)) return;
  context.report(express ? node.expression : node.arguments[0], RULE_ID, MESSAGE);
}

export { check };
