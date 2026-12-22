// Which names share a state value on the running path, and which operations change that value in place.
import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  literalKey,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { isBuiltInMember, memberSymbol } from './callback-completion.js';
import { isSkippedByInitialValue } from './react-state-initial.js';
import {
  assignedIdentifiers,
  isReboundBeforeReaction,
  isReboundOnlyFurtherAlong,
  writtenSymbol,
} from './react-state-setter.js';
import { walkNodes } from './walk.js';
import { isAccess, isAssignmentOperator } from './source-helpers.js';
import type { AccessExpression } from './source-helpers.js';
import type { Expression, GetAccessorDeclaration, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// What a binding refers to once assigned: another binding's value, or `undefined` when that is not known. A binding
// with no entry refers to itself. While a path is tried, `changes` keeps what each binding it assigns referred to
// before, so undoing the path costs what it assigned rather than every alias known.
interface Aliases {
  referents: Map<object, object | undefined>;
  changes: Map<object, object | undefined> | undefined;
}

// A branch may leave the binding unchanged even when the joined value is no longer known.
const uncertainReferent = {};

// Array methods that change the array they are called on.
const mutatingArrayMethods = new Set([
  'push',
  'pop',
  'shift',
  'unshift',
  'splice',
  'sort',
  'reverse',
  'fill',
  'copyWithin',
]);
// The default library interfaces that declare the array methods of arrays, tuples and typed arrays.
const indexedListOwner = /^(?:(?:Readonly)?Array|(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?Array)$/;
// Map and Set methods that change the collection they are called on.
const mutatingCollectionMethods = new Set(['set', 'add', 'delete', 'clear']);
const collectionTypeNames = new Set(['Map', 'Set', 'WeakMap', 'WeakSet']);
// The default library interfaces that declare those methods.
const collectionOwner = /^(?:Weak)?(?:Map|Set)$/;

// A binding known until a different function can write it.
class WithheldReferent {
  readonly value: object;

  constructor(value: object) {
    this.value = value;
  }
}

function referentOf(symbol: object, aliases: Aliases): object | undefined {
  return aliases.referents.has(symbol) ? aliases.referents.get(symbol) : symbol;
}

function mayReferToItself(symbol: object, aliases: Aliases): boolean {
  const referent = referentOf(symbol, aliases);
  return referent === symbol || referent === uncertainReferent;
}

function assignReferent(aliases: Aliases, symbol: object, referent: object | undefined) {
  const previous = referentOf(symbol, aliases);
  if (previous === referent) return;
  if (aliases.changes && !aliases.changes.has(symbol)) aliases.changes.set(symbol, previous);
  aliases.referents.set(symbol, referent);
}

// Runs a path, undoes what it assigned and returns what each of those bindings referred to at its end.
function tryPath(aliases: Aliases, walkPath: () => void): Map<object, object | undefined> {
  const outerChanges = aliases.changes;
  const changes = new Map<object, object | undefined>();
  aliases.changes = changes;
  walkPath();
  aliases.changes = outerChanges;
  const outcome = new Map<object, object | undefined>();
  for (const [symbol, previous] of changes) {
    outcome.set(symbol, referentOf(symbol, aliases));
    aliases.referents.set(symbol, previous);
  }
  return outcome;
}

// Runs each path from the same starting aliases. An alias stays known afterwards only when every path agrees on it, so
// what one arm or a possibly skipped part assigns never reaches code that can run without it.
function walkAlternatives(aliases: Aliases, paths: (() => void)[], keepWithheld = false) {
  const outcomes = paths.map((walkPath) => tryPath(aliases, walkPath));
  for (const symbol of new Set(outcomes.flatMap((outcome) => [...outcome.keys()]))) {
    const unchanged = referentOf(symbol, aliases);
    const referents = outcomes.map((outcome) => (outcome.has(symbol) ? outcome.get(symbol) : unchanged));
    const [agreed] = referents;
    // Two paths can wrap the same value independently. It still needs the same proof at the read.
    const allAgree = referents.every(
      (referent) =>
        referent === agreed ||
        (referent instanceof WithheldReferent && agreed instanceof WithheldReferent && referent.value === agreed.value),
    );
    // A settling reaction can read its prefix again. An ordered read still has to prove it can use this value.
    const unavailable = keepWithheld && unchanged instanceof WithheldReferent ? unchanged : uncertainReferent;
    assignReferent(aliases, symbol, allAgree ? agreed : unavailable);
  }
}

// `get rows() { return this.stored; }` beside a plain `stored` property gives the stored value, not a new one.
function returnsOwnData(getter: GetAccessorDeclaration): boolean {
  const holder = getter.parent;
  const statements = getter.body?.statements;
  const statement = statements?.[0];
  if (!ts.isObjectLiteralExpression(holder) || statements?.length !== 1 || !statement) return false;
  if (!ts.isReturnStatement(statement) || !statement.expression) return false;
  const returned = unwrapExpression(statement.expression);
  if (!isAccess(returned) || unwrapExpression(returned.expression).kind !== ts.SyntaxKind.ThisKeyword) return false;
  const field = staticMemberName(returned);
  const property = field === undefined ? undefined : effectiveProperty(holder, field);
  if (property === undefined || property === 'unknown') return false;
  return ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property);
}

const arrayIndexLimit = 2 ** 32 - 1;

function isArrayIndexKey(name: string): boolean {
  const index = Number(name);
  return Number.isInteger(index) && index >= 0 && index < arrayIndexLimit && String(index) === name;
}

// A getter may build a new value on every read, so what is read through one is not known to be part of state unless the
// getter only hands back a stored property. An unresolved computed read might also be a getter.
function getterRead(access: AccessExpression, checker: CheckerAdapter): boolean | undefined {
  let member;
  if (ts.isElementAccessExpression(access) && staticMemberName(access) === undefined) {
    let key = unwrapExpression(access.argumentExpression);
    // Only the final operand supplies the key. The caller still evaluates all operands in order.
    while (ts.isBinaryExpression(key) && key.operatorToken.kind === ts.SyntaxKind.CommaToken)
      key = unwrapExpression(key.right);
    const initializer = ts.isIdentifier(key) ? constInitializer(key, checker) : key;
    const name = initializer && literalKey(initializer);
    if (name === undefined) return;
    const receiver = checker.getNonNullableType(checker.getTypeAtLocation(access.expression));
    member = checker.getPropertyOfType(receiver, name);
    // An indexed element need not have its own property symbol. Named accessors take priority over the index.
    if (!member?.declarations?.length && !(isArrayIndexKey(name) && checker.isArrayType(receiver))) {
      const numeric = String(Number(name)) === name;
      const matchingIndex = checker
        .getIndexInfosOfType(receiver)
        .some(({ keyType }) =>
          Boolean(keyType.flags & ts.TypeFlags.String || (numeric && keyType.flags & ts.TypeFlags.Number)),
        );
      if (!matchingIndex) return;
    }
  } else {
    member = memberSymbol(access, checker);
  }
  return (member?.declarations ?? []).some(
    (declaration: Node) => ts.isGetAccessorDeclaration(declaration) && !returnsOwnData(declaration),
  );
}

function readsGetter(access: AccessExpression, checker: CheckerAdapter): boolean {
  return getterRead(access, checker) === true;
}

// An alias is followed back to the state it points at, so `const alias = items; alias.push(x)` changes `items`.
function heldByRoot(expression: Expression, checker: CheckerAdapter, aliases: Aliases): object | undefined {
  let current = unwrapExpression(expression);
  while (isAccess(current)) {
    if (getterRead(current, checker) !== false) return;
    current = unwrapExpression(current.expression);
  }
  const symbol = ts.isIdentifier(current) ? checker.getSymbolAtLocation(current) : undefined;
  const referent = symbol && referentOf(symbol, aliases);
  return referent === uncertainReferent ? undefined : referent;
}

function stateSymbolOfRoot(expression: Expression, checker: CheckerAdapter, aliases: Aliases): object | undefined {
  const referent = heldByRoot(expression, checker, aliases);
  return referent instanceof WithheldReferent ? undefined : referent;
}

// A method with no declaration, as a local class's index signature leaves it, is only trusted on a type that the default
// library declares. A declared method is checked by its own declarations.
function isCollection(access: AccessExpression, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(access.expression));
  const symbol = type.getSymbol();
  if (!symbol || !collectionTypeNames.has(symbol.name)) return false;
  if (memberSymbol(access, checker)?.declarations?.length) return true;
  return Boolean(
    symbol.declarations?.some((declaration: Node) => isDefaultLibrary(checker, declaration.getSourceFile())),
  );
}

// Arrays, tuples and typed arrays have numeric indexes, but so may a custom object, whose methods the caller checks
// separately. An unresolved or generic type is trusted, and so is `never`, which is what state initialized with only
// `null` or `undefined` narrows to.
function mayBeIndexedList(receiver: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(receiver));
  const members = type.isUnion() && type.types ? type.types : [type];
  const trustedFlags = ts.TypeFlags.Any | ts.TypeFlags.TypeParameter | ts.TypeFlags.Never;
  return members.every(
    (member) =>
      Boolean(member.flags & trustedFlags) ||
      checker.isArrayType(member) ||
      checker.getIndexInfosOfType(member).some((index) => index.keyType.flags & ts.TypeFlags.Number),
  );
}

function isMutatingCall(callee: Expression, checker: CheckerAdapter): callee is AccessExpression {
  if (!isAccess(callee)) return false;
  const method = staticMemberName(callee);
  if (method === undefined) return false;
  if (mutatingArrayMethods.has(method))
    return mayBeIndexedList(callee.expression, checker) && isBuiltInMember(callee, indexedListOwner, checker);
  if (!mutatingCollectionMethods.has(method)) return false;
  // The type rules out untyped receivers and local look-alikes, and the declaration a method of another owner.
  return isCollection(callee, checker) && isBuiltInMember(callee, collectionOwner, checker);
}

function withheldValueAt(name: Identifier, referent: WithheldReferent, checker: CheckerAdapter): object | undefined {
  if (isReboundBeforeReaction(name, name, checker)) return;
  return isReboundOnlyFurtherAlong(name, checker) ? referent.value : undefined;
}

// The state a mutation of `receiver` changes. A promise reaction reads an alias when it runs, which may be after
// something else has given the alias another value.
function mutatedStateOf(receiver: Expression, checker: CheckerAdapter, aliases: Aliases): object | undefined {
  const referent = heldByRoot(receiver, checker, aliases);
  let root = unwrapExpression(receiver);
  while (isAccess(root)) root = unwrapExpression(root.expression);
  if (!referent || !ts.isIdentifier(root) || referent === checker.getSymbolAtLocation(root)) return referent;
  if (referent instanceof WithheldReferent) return withheldValueAt(root, referent, checker);
  return isReboundBeforeReaction(root, root, checker) ? undefined : referent;
}

function mutatedSymbolOf(node: Node, checker: CheckerAdapter, aliases: Aliases): object | undefined {
  if (ts.isCallExpression(node)) {
    const callee = unwrapExpression(node.expression);
    // A call result in the chain (`items.map(...).sort()`) is a copy, and the root lookup finds no state behind it.
    return isMutatingCall(callee, checker) ? mutatedStateOf(callee.expression, checker, aliases) : undefined;
  }
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) {
    const target = unwrapExpression(node.left);
    // A logical assignment is skipped only when the value that state holds is known; a declared or asserted type does
    // not show it.
    if (!isAccess(target) || isSkippedByInitialValue(node.operatorToken.kind, target, checker)) return;
    return mutatedStateOf(target.expression, checker, aliases);
  }
  if (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) {
    const isStep = node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
    const target = unwrapExpression(node.operand);
    return isStep && isAccess(target) ? mutatedStateOf(target.expression, checker, aliases) : undefined;
  }
}

// Every name written in `target`, including destructured ones, no longer has a known value.
function forgetWritten(target: Node, checker: CheckerAdapter, aliases: Aliases) {
  walkNodes(target, (node: Node) => {
    if (!ts.isIdentifier(node) || !ts.isAssignmentTarget(node)) return;
    const symbol = writtenSymbol(node, checker);
    if (symbol) assignReferent(aliases, symbol, undefined);
  });
}

// Writes other than `name = value`, such as `[alias] = [[]]`, `alias &&= copy` or `for (alias of lists)`.
function forgetOverwritten(node: Node, checker: CheckerAdapter, aliases: Aliases) {
  const parent = node.parent;
  // A loop assigns its target before the body runs, so it is forgotten as soon as the target is reached.
  if ((ts.isForOfStatement(parent) || ts.isForInStatement(parent)) && parent.initializer === node)
    forgetWritten(node, checker, aliases);
  if (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node))
    forgetWritten(node.operand, checker, aliases);
  else if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) {
    const isPlainName = node.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isIdentifier(node.left);
    if (!isPlainName) forgetWritten(node.left, checker, aliases);
  }
}

// For each symbol a name can refer to, the functions that assign it. Resolved once per name, so many aliases that share
// a name do not resolve the same writes again.
type WritersByName = Map<string, Map<object, Set<Node | undefined>>>;

function writersOf(name: Identifier, checker: CheckerAdapter, writersByName: WritersByName) {
  const cached = writersByName.get(name.text);
  if (cached) return cached;
  const writers = new Map<object, Set<Node | undefined>>();
  for (const target of assignedIdentifiers(name.getSourceFile()).get(name.text) ?? []) {
    const symbol = writtenSymbol(target, checker);
    if (!symbol) continue;
    const owner = ts.findAncestor(target, ts.isFunctionLike);
    const owners = writers.get(symbol);
    if (owners) owners.add(owner);
    else writers.set(symbol, new Set([owner]));
  }
  writersByName.set(name.text, writers);
  return writers;
}

// Another function may run at any point, so a binding it assigns has no value that source order can show.
function isWrittenByAnotherFunction(name: Identifier, checker: CheckerAdapter, writersByName: WritersByName): boolean {
  const symbol = checker.getSymbolAtLocation(name);
  const declaration = symbol?.declarations?.[0];
  if (!symbol || !declaration) return false;
  const declaringFunction = ts.findAncestor(declaration, ts.isFunctionLike);
  const owners = writersOf(name, checker, writersByName).get(symbol);
  return owners !== undefined && (owners.size > 1 || !owners.has(declaringFunction));
}

// Array lookups that hand back one of the list's own elements, so changing the element changes the state value.
const elementLookupMethods = new Set(['find', 'findLast', 'at']);

// Bounds the walk up a class hierarchy; real element classes sit a few levels below `Array`.
const maxBaseDepth = 8;

// Only a getter named by an array index, or by a computed key that may be one, can answer a numeric element read. A
// symbol key, such as `[Symbol.iterator]` or a declared `unique symbol`, never is.
function mayAnswerNumericRead(name: Node, checker: CheckerAdapter): boolean {
  const key = ts.isComputedPropertyName(name) ? unwrapExpression(name.expression) : name;
  if (ts.isNumericLiteral(key) || ts.isStringLiteral(key)) return isArrayIndexKey(key.text);
  if (!ts.isComputedPropertyName(name)) return false;
  return !(checker.getTypeAtLocation(key).flags & ts.TypeFlags.ESSymbolLike);
}

// A static accessor belongs to the class, not to the instances whose elements are read.
function isInstanceGetter(member: Node): member is GetAccessorDeclaration {
  return (
    ts.isGetAccessorDeclaration(member) &&
    !member.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword)
  );
}

function declaresCopyingGetter(declaration: Node, numericOnly: boolean, checker: CheckerAdapter): boolean {
  const members =
    ts.isClassLike(declaration) || ts.isInterfaceDeclaration(declaration) || ts.isTypeLiteralNode(declaration)
      ? declaration.members
      : ts.isObjectLiteralExpression(declaration)
        ? declaration.properties
        : [];
  return members.some(
    (member: Node) =>
      isInstanceGetter(member) &&
      !returnsOwnData(member) &&
      (!numericOnly || mayAnswerNumericRead(member.name, checker)),
  );
}

// A getter such as `get 0()` may build a fresh value on every read. Element lookups by built-in methods read through
// it too, and so may an index the analysis cannot resolve. The receiver's type, the members of a union or
// intersection, and their base classes are searched, for getters a numeric key can reach when `numericOnly` is set.
function declaresGetter(receiver: Expression, checker: CheckerAdapter, numericOnly: boolean): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(receiver));
  // Only a union or intersection has members; the native engine's `types` throws on any other type.
  const isComposite = Boolean(type.flags & (ts.TypeFlags.Union | ts.TypeFlags.Intersection));
  const pending = (isComposite && type.types ? type.types : [type]).map((member) => ({ type: member, depth: 0 }));
  const visited = new Set<object>();
  for (let next = pending.pop(); next; next = pending.pop()) {
    if (visited.has(next.type)) continue;
    visited.add(next.type);
    const declarations = next.type.getSymbol()?.declarations ?? [];
    if (declarations.some((declaration: Node) => declaresCopyingGetter(declaration, numericOnly, checker))) return true;
    const isClassOrInterface = declarations.some(
      (declaration: Node) => ts.isClassLike(declaration) || ts.isInterfaceDeclaration(declaration),
    );
    if (!isClassOrInterface || next.depth + 1 >= maxBaseDepth) continue;
    for (const base of checker.getBaseTypes(next.type)) pending.push({ type: base, depth: next.depth + 1 });
  }
  return false;
}

function isNumericKey(key: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(key));
  const members = type.isUnion() && type.types ? type.types : [type];
  return members.every((member) => Boolean(member.flags & ts.TypeFlags.NumberLike));
}

// `items[i]` reads an element unless a getter may answer it.
function readsElement(access: AccessExpression, checker: CheckerAdapter): boolean {
  const read = getterRead(access, checker);
  if (read !== undefined) return !read;
  const numericOnly = ts.isElementAccessExpression(access) && isNumericKey(access.argumentExpression, checker);
  return !declaresGetter(access.expression, checker, numericOnly);
}

// The list `items` in `items.find(...)`, `items.at(i)` or `items[i]`: the element shares the list's state value.
// A getter such as `get 0()` may build a fresh value, so a read through one is not an element.
function elementLookupReceiver(value: Expression, checker: CheckerAdapter): Identifier | undefined {
  let receiver: Expression | undefined;
  if (
    ts.isElementAccessExpression(value) &&
    mayBeIndexedList(value.expression, checker) &&
    readsElement(value, checker)
  )
    receiver = value.expression;
  else if (ts.isCallExpression(value)) {
    const callee = unwrapExpression(value.expression);
    const method = isAccess(callee) ? staticMemberName(callee) : undefined;
    if (
      isAccess(callee) &&
      method !== undefined &&
      elementLookupMethods.has(method) &&
      mayBeIndexedList(callee.expression, checker) &&
      isBuiltInMember(callee, indexedListOwner, checker) &&
      !declaresGetter(callee.expression, checker, true)
    )
      receiver = callee.expression;
  }
  const root = receiver && unwrapExpression(receiver);
  return root && ts.isIdentifier(root) ? root : undefined;
}

// `const alias = items` makes `alias` another name for the same state value, until it is assigned something else.
// Only a plain name, or an element looked up in it (`items.find(...)`, `items[i]`), shares the value. The state
// binding itself stops referring to the state value when it is assigned a replacement.
function recordAlias(node: Node, checker: CheckerAdapter, aliases: Aliases, writersByName: WritersByName) {
  let name: Node;
  let value: Expression;
  if (ts.isVariableDeclaration(node) && node.initializer) {
    name = node.name;
    value = node.initializer;
  } else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    name = node.left;
    value = node.right;
  } else return;
  if (!ts.isIdentifier(name)) return;
  const aliasSymbol = checker.getSymbolAtLocation(name);
  if (!aliasSymbol) return;
  const named = unwrapExpression(value);
  const copied = ts.isIdentifier(named) ? named : elementLookupReceiver(named, checker);
  const namedSymbol = copied && checker.getSymbolAtLocation(copied);
  const held = namedSymbol && referentOf(namedSymbol, aliases);
  const shared = held instanceof WithheldReferent ? copied && withheldValueAt(copied, held, checker) : held;
  // `rows = rows[0]` gives the state binding one of its elements: a value inside the state, not the state itself.
  const referent = copied !== named && shared === aliasSymbol ? undefined : shared;
  // Giving a binding its own value back is not an alias, so writes elsewhere do not matter to it.
  const isWithheld =
    referent !== undefined &&
    referent !== uncertainReferent &&
    referent !== aliasSymbol &&
    isWrittenByAnotherFunction(name, checker, writersByName);
  assignReferent(aliases, aliasSymbol, isWithheld ? new WithheldReferent(referent) : referent);
}

export {
  readsGetter,
  forgetOverwritten,
  forgetWritten,
  mayReferToItself,
  mutatedSymbolOf,
  recordAlias,
  stateSymbolOfRoot,
  tryPath,
  walkAlternatives,
};
export type { Aliases, WritersByName };
