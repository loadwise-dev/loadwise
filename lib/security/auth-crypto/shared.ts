// Helpers the auth and crypto rules share: library function names, constant resolution and name
// matching.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, referencesOf, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom, isRequireCall, moduleName } from '../bindings.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SignatureDeclaration,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, LibraryCall, SecurityRuleContext } from '../../shared/types.js';

const constantDepthLimit = 3;
const mentionCache = new WeakMap<SourceFile, Map<string, boolean>>();

// A cheap per-file gate: most files never mention the library, so their calls need no resolution.
function fileMentions(sourceFile: SourceFile, fragments: readonly string[]) {
  let cached = mentionCache.get(sourceFile);
  if (!cached) mentionCache.set(sourceFile, (cached = new Map<string, boolean>()));
  const key = fragments.join('|');
  if (!cached.has(key))
    cached.set(
      key,
      fragments.some((fragment) => sourceFile.text.includes(fragment)),
    );
  return cached.get(key);
}

// Keyed by checker first: the typed and untyped passes over one tree must not share answers.
const callInfoCache = new WeakMap<CheckerAdapter, WeakMap<CallExpression, LibraryCall | undefined>>();

// context.libraryCall resolves types, so each call is resolved once for every rule that asks.
function libraryInfo(call: CallExpression, context: SecurityRuleContext) {
  let calls = callInfoCache.get(context.checker);
  if (!calls) callInfoCache.set(context.checker, (calls = new WeakMap()));
  if (!calls.has(call)) calls.set(call, context.libraryCall(call));
  return calls.get(call);
}

// The name of the library function a call reaches (`verify` for `jwt.verify()` and for `verify()`
// imported from jsonwebtoken), or undefined when the call is not into one of `modules`.
function libraryFunction(call: CallExpression, context: SecurityRuleContext, modules: readonly string[]) {
  const info = libraryInfo(call, context);
  if (!info?.module || !modules.includes(info.module)) return;
  const name = info.method ?? info.exported;
  return name === 'default' ? undefined : name;
}

export function isWebCryptoObject(owner: Expression, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(owner)) {
    if (isUnshadowedGlobal(owner, 'crypto', checker)) return true;
    const binding = moduleBinding(owner, checker);
    return binding?.module === 'crypto' && ['default', '*', 'webcrypto'].includes(binding.exported ?? '');
  }
  if (!(ts.isPropertyAccessExpression(owner) || ts.isElementAccessExpression(owner))) return false;
  const member = staticMemberName(owner);
  const base = ts.skipOuterExpressions(owner.expression);
  if (member === 'crypto')
    return ['globalThis', 'window', 'self'].some((name) => isUnshadowedGlobal(base, name, checker));
  if (member !== 'webcrypto' || !ts.isIdentifier(base)) return false;
  const binding = moduleBinding(base, checker);
  return binding?.module === 'crypto' && (binding.exported === 'default' || binding.exported === '*');
}

function moduleBinding(node: Expression, checker: CheckerAdapter) {
  if (isRequireCall(node)) {
    if (isUnshadowedGlobal(node.expression, 'require', checker))
      return { module: moduleName(node.arguments[0].text), exported: '*' };
    return;
  }
  if (!ts.isIdentifier(node)) return;
  const declaration = checker.getSymbolAtLocation(node)?.declarations?.[0];
  const variable = declaration && ts.isBindingElement(declaration) ? declaration.parent.parent : declaration;
  if (variable && ts.isVariableDeclaration(variable) && variable.initializer) {
    if (!(variable.parent.flags & ts.NodeFlags.Const)) return;
    const initializer = ts.skipOuterExpressions(variable.initializer);
    if (!isRequireCall(initializer) || !isUnshadowedGlobal(initializer.expression, 'require', checker)) return;
  }
  return importedFrom(node, checker);
}

// Follows `const x = <expression>` chains in the same program to the expression that defines the
// value, also from the name of a shorthand `{ x }` property.
function resolveConstant(expression: Expression, checker: CheckerAdapter, depth = 0): Expression {
  const node = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(node) || depth > constantDepthLimit) return node;
  const declaration = variableDeclarationOf(node, checker);
  const isConstant = declaration && declaration.parent.flags & ts.NodeFlags.Const;
  return isConstant && declaration.initializer ? resolveConstant(declaration.initializer, checker, depth + 1) : node;
}

// The variable an identifier names, also from the name of a shorthand `{ x }` property.
function variableDeclarationOf(identifier: Identifier, checker: CheckerAdapter): VariableDeclaration | undefined {
  const symbol = ts.isShorthandPropertyAssignment(identifier.parent)
    ? checker.getShorthandAssignmentValueSymbol(identifier.parent)
    : checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) ? declaration : undefined;
}

// A `const`, or a `let` that this file never assigns again, so its initializer is the value.
function isNeverReassigned(declaration: VariableDeclaration, context: SecurityRuleContext) {
  if (declaration.parent.flags & ts.NodeFlags.Const) return true;
  if (!(declaration.parent.flags & ts.NodeFlags.Let) || !ts.isIdentifier(declaration.name)) return false;
  return !referencesOf(declaration.name, context.sourceFile, context.checker).some((reference) => {
    let use: Node = reference;
    while (ts.isOuterExpression(use.parent)) use = use.parent;
    return ts.isAssignmentTarget(use);
  });
}

// resolveConstant that also follows `let` variables never reassigned.
function resolveStable(expression: Expression, context: SecurityRuleContext, depth = 0): Expression {
  const node = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(node) || depth > constantDepthLimit) return node;
  const declaration = variableDeclarationOf(node, context.checker);
  return declaration?.initializer && isNeverReassigned(declaration, context)
    ? resolveStable(declaration.initializer, context, depth + 1)
    : node;
}

function propertyKeyName(nameNode: Node | undefined): string | undefined {
  if (!nameNode) return;
  if (ts.isIdentifier(nameNode) || ts.isStringLiteralLike(nameNode)) return nameNode.text;
}

// `secret` for `config.secret`, `config['secret']` and `secret`.
function lastSegment(node: Node) {
  const expression = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(expression)) return expression.text;
  if (ts.isPropertyAccessExpression(expression)) return expression.name.text;
  if (ts.isElementAccessExpression(expression) && ts.isStringLiteralLike(expression.argumentExpression))
    return expression.argumentExpression.text;
}

function findProperty(objectLiteral: ObjectLiteralExpression, name: string) {
  return objectLiteral.properties.find(
    (property): property is PropertyAssignment | ShorthandPropertyAssignment =>
      (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
      propertyKeyName(property.name) === name,
  );
}

function hasSpread(objectLiteral: ObjectLiteralExpression) {
  return objectLiteral.properties.some((property) => ts.isSpreadAssignment(property));
}

// `userPassword` -> ['user', 'password']; `JWT_SECRET` -> ['jwt', 'secret']; `OTPCode` -> ['otp',
// 'code'].
function nameWords(name: string): string[] {
  return name
    .split(/[^A-Za-z0-9]+|(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])/)
    .filter(Boolean)
    .map((word) => word.toLowerCase());
}

// The name a function is declared or assigned under: `generateToken`, `const generateToken = () =>
// ...`, a method.
function functionName(fn: SignatureDeclaration): string | undefined {
  if (fn.name && (ts.isIdentifier(fn.name) || ts.isStringLiteralLike(fn.name))) return fn.name.text;
  const parent = fn.parent;
  if (parent && ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) return parent.name.text;
  if (parent && (ts.isPropertyAssignment(parent) || ts.isPropertyDeclaration(parent)))
    return propertyKeyName(parent.name);
}

function isFunctionExpressionLike(node: Node) {
  const expression = ts.skipOuterExpressions(node);
  return ts.isArrowFunction(expression) || ts.isFunctionExpression(expression);
}

// Node's `createHash` accepts `sha-1` and `SHA-256` as aliases of `sha1` and `sha256`.
function digestName(algorithm: string) {
  return algorithm.toLowerCase().replace(/^sha-(?=\d+$)/, 'sha');
}

export {
  digestName,
  fileMentions,
  libraryInfo,
  libraryFunction,
  moduleBinding,
  resolveConstant,
  resolveStable,
  variableDeclarationOf,
  propertyKeyName,
  lastSegment,
  findProperty,
  hasSpread,
  nameWords,
  functionName,
  isFunctionExpressionLike,
};
export { referencesOf } from '../../shared/analysis/ast-semantics.js';
