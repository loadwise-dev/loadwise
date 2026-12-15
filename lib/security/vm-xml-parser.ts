import { ts } from '../shared/analysis/compiler.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import {
  isUnshadowedGlobal,
  referencesOf,
  resolveImportedBinding,
  symbolOf,
} from '../shared/analysis/ast-semantics.js';
import { resolveConstant, variableDeclarationOf } from './auth-crypto/shared.js';
import { mayChangeBeforeUse } from './auth-crypto/value-changes.js';
import { returnedExpressions } from './taint/summaries.js';
import type { SecurityRuleContext } from '../shared/types.js';
import type { Expression, Identifier, Node } from 'typescript';

const maxLoaderDepth = 8;

// Some CommonJS builds wrap a native ESM import to prevent downlevel rewriting.
// Recognize only the literal forwarding body, never evaluate the loader.
function nativeImport(expression: Expression, { checker }: SecurityRuleContext) {
  const loader = resolveConstant(expression, checker);
  if (loader.kind === ts.SyntaxKind.ImportKeyword) return true;
  if (!ts.isNewExpression(loader) || !isUnshadowedGlobal(loader.expression, 'Function', checker)) return false;
  if (loader.arguments?.length !== 2) return false;
  const [parameter, body] = loader.arguments;
  return (
    ts.isStringLiteral(parameter) &&
    /^[a-zA-Z_$][\w$]*$/.test(parameter.text) &&
    ts.isStringLiteral(body) &&
    body.text.trim() === `return import(${parameter.text})`
  );
}

// A lazy import cache must have just one possible value. Reject aliases and writes through it.
function cachedImport(references: Identifier[]) {
  let initializer: Expression | undefined;
  for (const reference of references) {
    const binary = reference.parent;
    if (!ts.isBinaryExpression(binary) || binary.left !== reference) return;
    if (
      binary.operatorToken.kind === ts.SyntaxKind.EqualsEqualsToken &&
      binary.right.kind === ts.SyntaxKind.NullKeyword
    )
      continue;
    if (initializer || binary.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    initializer = binary.right;
  }
  return initializer;
}

function readsParseOption({ parent }: Identifier) {
  return ts.isPropertyAccessExpression(parent) && parent.name.text === 'ParseOption' && !ts.isAssignmentTarget(parent);
}

function moduleBinding(identifier: Identifier, context: SecurityRuleContext, depth: number): boolean {
  const declaration = symbolOf(identifier, context.checker)?.declarations?.[0];
  if (!declaration || !(ts.isVariableDeclaration(declaration) || ts.isNamespaceImport(declaration))) return false;
  if (!ts.isIdentifier(declaration.name)) return false;
  const references = referencesOf(declaration.name, context.sourceFile, context.checker).filter(
    (ref) => ref !== identifier,
  );
  if (ts.isNamespaceImport(declaration)) {
    return (
      references.every(readsParseOption) &&
      resolveImportedBinding(identifier, context.checker)?.module === 'libxml2-wasm'
    );
  }
  if (declaration.initializer && (!isConstDeclaration(declaration) || !references.every(readsParseOption)))
    return false;
  const source = declaration.initializer ?? cachedImport(references);
  return !!source && xmlModule(source, context, depth + 1);
}

function xmlModule(expression: Expression, context: SecurityRuleContext, depth = 0): boolean {
  if (depth > maxLoaderDepth) return false;
  const { checker } = context;
  const value = ts.skipOuterExpressions(expression);
  if (ts.isAwaitExpression(value)) return xmlModule(value.expression, context, depth + 1);
  if (ts.isIdentifier(value)) return moduleBinding(value, context, depth);
  if (!ts.isCallExpression(value)) return false;
  const [specifier] = value.arguments;
  if (specifier)
    return (
      value.arguments.length === 1 &&
      ts.isStringLiteral(specifier) &&
      specifier.text === 'libxml2-wasm' &&
      nativeImport(value.expression, context)
    );
  const callee = resolveConstant(value.expression, checker);
  const loader = ts.isIdentifier(callee) ? checker.getSymbolAtLocation(callee)?.valueDeclaration : callee;
  if (!loader || !(ts.isArrowFunction(loader) || ts.isFunctionDeclaration(loader)) || loader.parameters.length)
    return false;
  if (
    ts.isFunctionDeclaration(loader) &&
    loader.name &&
    referencesOf(loader.name, context.sourceFile, checker).some((reference) => ts.isAssignmentTarget(reference))
  )
    return false;
  const returned = returnedExpressions(loader);
  return returned?.length === 1 && xmlModule(returned[0], context, depth + 1);
}

function createsContext(reference: Node, context: SecurityRuleContext) {
  const call = reference.parent;
  if (!ts.isCallExpression(call) || call.arguments.length !== 1 || !ts.isPropertyAccessExpression(call.expression))
    return false;
  const binding = resolveImportedBinding(call.expression.expression, context.checker);
  return (
    binding?.module === 'vm' &&
    (binding.exported === 'default' || binding.exported === '*') &&
    call.expression.name.text === 'createContext'
  );
}

export function fixedXmlParser(receiver: Expression, sandbox: Expression, context: SecurityRuleContext) {
  if (
    ts.isIdentifier(sandbox) &&
    !ts.isObjectLiteralExpression(variableDeclarationOf(sandbox, context.checker)?.initializer ?? sandbox)
  )
    return false;
  if (mayChangeBeforeUse(sandbox, context, sandbox, sandbox.parent, (reference) => createsContext(reference, context)))
    return false;
  return xmlModule(receiver, context);
}
