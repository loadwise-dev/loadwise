// Whether code may change the time limit of a const options object after its literal.
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, staticMemberName, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import type {
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  PropertyAccessExpression,
  SignatureDeclaration,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { isLoopStatement } from '../../shared/analysis/ast-helpers.js';

interface LimitWatch {
  literal: ObjectLiteralExpression;
  limitKeys: readonly string[];
  // `&&=` only writes over a truthy value.
  truthyKeys: readonly string[];
  // Without an own signal, a new prototype can supply one.
  mayInheritSignal: boolean;
  // Whether a call that redefines the object can run before the request reads it.
  runsBeforeRequest: (write: Node) => boolean;
  // Bindings already followed, apart for helpers called too late to redefine the object.
  visited: { early: Set<Node>; late: Set<Node> };
  followed: Set<Node>;
}

type Binding = VariableDeclaration | ParameterDeclaration | BindingElement;

// A file's identifiers by name, and the uses of each declaration by name and position. Both are kept
// because every request that shares a helper asks again.
const identifierNames = new WeakMap<SourceFile, Map<string, Identifier[]>>();
const declarationUses = new WeakMap<SourceFile, Map<string, Map<number, Identifier[]>>>();

function addTo<Key>(groups: Map<Key, Identifier[]>, key: Key, identifier: Identifier): void {
  const group = groups.get(key);
  if (group) group.push(identifier);
  else groups.set(key, [identifier]);
}

function identifiersNamed(sourceFile: SourceFile, name: string): readonly Identifier[] {
  let names = identifierNames.get(sourceFile);
  if (!names) {
    const found = new Map<string, Identifier[]>();
    (function visit(node: Node): void {
      if (ts.isIdentifier(node)) addTo(found, node.text, node);
      ts.forEachChild(node, visit);
    })(sourceFile);
    identifierNames.set(sourceFile, (names = found));
  }
  return names.get(name) ?? [];
}

// Resolves every identifier of one name once, grouped by where it is declared.
function usesByPosition(sourceFile: SourceFile, name: string, checker: CheckerAdapter): Map<number, Identifier[]> {
  const names = declarationUses.get(sourceFile) ?? new Map<string, Map<number, Identifier[]>>();
  declarationUses.set(sourceFile, names);
  const known = names.get(name);
  if (known) return known;
  const positions = new Map<number, Identifier[]>();
  for (const identifier of identifiersNamed(sourceFile, name)) {
    const target = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
    if (target?.getSourceFile() === sourceFile) addTo(positions, target.pos, identifier);
  }
  names.set(name, positions);
  return positions;
}

// Every use of a variable or parameter in its file.
function bindingUses(declaration: Binding, checker: CheckerAdapter): Identifier[] {
  if (!ts.isIdentifier(declaration.name)) return [];
  const positions = usesByPosition(declaration.getSourceFile(), declaration.name.text, checker);
  return (positions.get(declaration.pos) ?? []).filter((use) => use !== declaration.name);
}

function contains(outer: Node, inner: Node): boolean {
  return outer.pos <= inner.pos && inner.end <= outer.end;
}

function orderBeforeRequest(literal: Node, request: Node): (write: Node) => boolean {
  const sameExecutionBody = ts.findAncestor(literal, ts.isFunctionLike) === ts.findAncestor(request, ts.isFunctionLike);
  return (write) => {
    // A loop that keeps the same object runs a later write before its next request.
    if (
      ts.findAncestor(write, (node) => isLoopStatement(node) && contains(node, request) && !contains(node, literal))
    ) {
      return true;
    }
    return write.pos >= literal.end && (!sameExecutionBody || write.pos < request.pos);
  };
}

// An assignment, update, destructuring target or `delete` of `options.key` or `options[key]`.
function writesMember(access: PropertyAccessExpression | ElementAccessExpression, watch: LimitWatch): boolean {
  const target = outsideWrappers(access);
  const parent = target.parent;
  if (!ts.isAssignmentTarget(target) && !ts.isDeleteExpression(parent)) return false;
  const key = staticMemberName(access);
  if (key === undefined) return ts.isElementAccessExpression(access);
  if (key === '__proto__') return watch.mayInheritSignal;
  if (!watch.limitKeys.includes(key)) return false;
  const isLogicalAnd =
    ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandEqualsToken;
  return !isLogicalAnd || watch.truthyKeys.includes(key);
}

function readsThis(node: Node): boolean {
  return node.kind === ts.SyntaxKind.ThisKeyword || (ts.forEachChild(node, readsThis) ?? false);
}

// A method or accessor of the literal runs with the object as `this`, so it can set a limit.
function runsOwnCode(access: PropertyAccessExpression | ElementAccessExpression, literal: ObjectLiteralExpression) {
  const key = staticMemberName(access);
  const target = outsideWrappers(access);
  const isCalled = ts.isCallExpression(target.parent) && target.parent.expression === target;
  return literal.properties.some((member) => {
    if (key !== undefined && staticPropertyName(member.name) !== key) return false;
    if (ts.isGetAccessorDeclaration(member) || ts.isSetAccessorDeclaration(member)) return readsThis(member);
    const method = ts.isPropertyAssignment(member) ? ts.skipOuterExpressions(member.initializer) : member;
    return isCalled && (ts.isMethodDeclaration(method) || ts.isFunctionExpression(method)) && readsThis(method);
  });
}

// `Object.defineProperties(options, descriptors)`, unless every descriptor is known to miss the limits.
function definesLimit(descriptors: Expression | undefined, limitKeys: readonly string[]): boolean {
  const literal = descriptors && ts.skipOuterExpressions(descriptors);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return true;
  return limitKeys.some((key) => effectiveProperty(literal, key) !== undefined);
}

// `Object.assign(options, ...)`, `Reflect.set(options, ...)` and the like.
function mutatesArgument(call: CallExpression, watch: LimitWatch): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const owner = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(owner) || (owner.text !== 'Object' && owner.text !== 'Reflect')) return false;
  const key = call.arguments[1];
  const touchesLimit = () => !key || !ts.isStringLiteralLike(key) || watch.limitKeys.includes(key.text);
  switch (staticMemberName(callee)) {
    case 'assign':
      return owner.text === 'Object';
    case 'set':
    case 'deleteProperty':
      return owner.text === 'Reflect' && touchesLimit();
    case 'defineProperty':
      return watch.runsBeforeRequest(call) && touchesLimit();
    case 'defineProperties':
      return watch.runsBeforeRequest(call) && definesLimit(key, watch.limitKeys);
    case 'setPrototypeOf':
      return watch.mayInheritSignal && watch.runsBeforeRequest(call);
    default:
      return false;
  }
}

// The function a callee names, when its body is visible here.
function calledFunction(call: CallExpression, checker: CheckerAdapter): SignatureDeclaration | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  let symbol = checker.getSymbolAtLocation(name);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  // The first declaration of an overloaded function is a signature; only the implementation has the writes.
  const implementation = symbol?.declarations?.find(
    (candidate) => (ts.isFunctionDeclaration(candidate) || ts.isMethodDeclaration(candidate)) && candidate.body,
  );
  const declaration = implementation ?? symbol?.declarations?.[0];
  if (!declaration) return;
  if (ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration) && !ts.isPropertyAssignment(declaration)) return;
  const value = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value))) return value;
}

// Whether a helper with a visible body writes through the parameter that receives the object.
function isWrittenByHelper(call: CallExpression, argument: Node, watch: LimitWatch, checker: CheckerAdapter): boolean {
  const position = call.arguments.findIndex((candidate) => candidate === argument);
  const parameters = calledFunction(call, checker)?.parameters.filter(
    (parameter) => !ts.isIdentifier(parameter.name) || parameter.name.text !== 'this',
  );
  const parameter = parameters?.[position];
  if (!parameter) return false;
  const runsBefore = watch.runsBeforeRequest(call);
  const followed = runsBefore ? watch.visited.early : watch.visited.late;
  return isWrittenThrough(parameter, { ...watch, followed, runsBeforeRequest: () => runsBefore }, checker);
}

// Follows the object through `const alias = options` and into local helpers.
function isWrittenThrough(declaration: Binding, watch: LimitWatch, checker: CheckerAdapter): boolean {
  if (watch.followed.has(declaration)) return false;
  watch.followed.add(declaration);
  return bindingUses(declaration, checker).some((use) => {
    const value = outsideWrappers(use);
    const parent = value.parent;
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === value
    ) {
      return writesMember(parent, watch) || runsOwnCode(parent, watch.literal);
    }
    if (ts.isCallExpression(parent) && parent.expression !== value) {
      return (
        (parent.arguments[0] === value && mutatesArgument(parent, watch)) ||
        isWrittenByHelper(parent, value, watch, checker)
      );
    }
    return ts.isVariableDeclaration(parent) && parent.initializer === value && isWrittenThrough(parent, watch, checker);
  });
}

function mayWriteLimit(
  literal: ObjectLiteralExpression,
  request: Identifier,
  limitKeys: readonly string[],
  truthyKeys: readonly string[],
  checker: CheckerAdapter,
): boolean {
  const declaration = checker.getSymbolAtLocation(request)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration)) return true;
  const visited = { early: new Set<Node>(), late: new Set<Node>() };
  const watch: LimitWatch = {
    visited,
    followed: visited.early,
    literal,
    limitKeys,
    truthyKeys,
    mayInheritSignal:
      limitKeys.length === 1 && limitKeys[0] === 'signal' && effectiveProperty(literal, 'signal') === undefined,
    runsBeforeRequest: orderBeforeRequest(literal, request),
  };
  return isWrittenThrough(declaration, watch, checker);
}

export { bindingUses, mayWriteLimit, orderBeforeRequest };
