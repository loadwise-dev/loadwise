// A `switch` over a union of string or number literals, or over an enum, that names only some members and has no
// `default`. The rule fires only where the gap shows: the function falls off its end after returning a value in other
// branches, or a variable declared without a value is read after the switch. Elsewhere a missing case may be meant.
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { isIgnoredSource, within as isWithin } from './source-helpers.js';
import { forEachExecutedNode, staticPropertyName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type {
  ArrowFunction,
  FunctionExpression,
  IfStatement,
  Statement,
  BinaryExpression,
  Block,
  CaseOrDefaultClause,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  SourceFile,
  SwitchStatement,
  TryStatement,
  TypeNode,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, Finding, TypeAdapter } from '../shared/types.js';

const minimumLiteralMembers = 2;
const literalFlags = ts.TypeFlags.StringLiteral | ts.TypeFlags.NumberLiteral;
const emptyValueFlags = ts.TypeFlags.Void | ts.TypeFlags.Undefined | ts.TypeFlags.Never;

interface LiteralMember {
  key: string;
  label: string;
  sortValue?: string | number;
}

// `Color.Blue` for an enum member, which reads better than its value (`2`).
function enumMemberLabel(type: TypeAdapter): string | undefined {
  const declaration = type.getSymbol()?.declarations?.[0];
  if (!declaration || !ts.isEnumMember(declaration) || !ts.isIdentifier(declaration.name)) return;
  return `${declaration.parent.name.text}.${declaration.name.text}`;
}

function literalMember(type: TypeAdapter): LiteralMember | undefined {
  if (type.flags & ts.TypeFlags.Null) return { key: 'null', label: 'null' };
  if (type.flags & ts.TypeFlags.Undefined) return { key: 'undefined', label: 'undefined' };
  if (!(type.flags & literalFlags) || (typeof type.value !== 'string' && typeof type.value !== 'number')) return;
  return {
    key: `${typeof type.value}:${type.value}`,
    label: enumMemberLabel(type) ?? JSON.stringify(type.value),
    sortValue: type.flags & ts.TypeFlags.EnumLiteral ? undefined : type.value,
  };
}

// The checker can order union members by the order in which unrelated types were queried.
// Order only the displayed raw literals, before JSON escaping changes their relative order.
function sortMissingCases(missing: LiteralMember[]): void {
  if (missing.length < 2) return;
  const sameKind = (member: LiteralMember): member is LiteralMember & { sortValue: string | number } =>
    member.sortValue !== undefined && typeof member.sortValue === typeof missing[0].sortValue;
  if (missing.every(sameKind)) {
    missing.sort(({ sortValue: left }, { sortValue: right }) => (left < right ? -1 : left > right ? 1 : 0));
  }
}

// The members of the switched value, or undefined when the type is not a plain union of string or number literals
// (so booleans, bigints and mixed object unions are left alone).
function literalMembers(type: TypeAdapter): LiteralMember[] | undefined {
  if (!type.isUnion() || !type.types) return;
  const members: LiteralMember[] = [];
  for (const member of type.types) {
    const literal = literalMember(member);
    if (!literal) return;
    members.push(literal);
  }
  return members.length >= minimumLiteralMembers ? members : undefined;
}

function coveredKeys(statement: SwitchStatement, checker: CheckerAdapter): Set<string> | undefined {
  const covered = new Set<string>();
  for (const clause of statement.caseBlock.clauses) {
    if (!ts.isCaseClause(clause)) return;
    const caseType = checker.getTypeAtLocation(clause.expression);
    const literal = literalMember(caseType);
    // A case that is not a literal (a variable, a call) could cover anything.
    if (!literal) return;
    covered.add(literal.key);
  }
  return covered;
}

function statementsOf(clauses: readonly CaseOrDefaultClause[]): Node[] {
  return clauses.flatMap((clause) => [...clause.statements]);
}

// A returned value that is itself void, undefined or never (a call to a `Promise<void>` helper or one that always throws)
// makes the fall-off harmless. `null` is a real value, so falling off the end instead of returning it is a gap.
function returnsValueWithin(root: Node, checker: CheckerAdapter): boolean {
  let found = false;
  const visit = (node: Node): void => {
    if (found || ts.isFunctionLike(node) || ts.isClassLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) found = !isEmptyValue(node.expression, checker);
    else ts.forEachChild(node, visit);
  };
  ts.forEachChild(root, visit);
  return found;
}

const undefinedAdmittingFlags = ts.TypeFlags.Undefined | ts.TypeFlags.Unknown;

function unionAdmitsUndefined(type: TypeAdapter): boolean {
  return type.isUnion() && (type.types ?? []).some((member) => (member.flags & ts.TypeFlags.Undefined) !== 0);
}

function hasAsyncModifier(node: Node): boolean {
  return (
    ts.canHaveModifiers(node) &&
    !!ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  );
}

// Only an async function unwraps a returned promise; a plain function hands the promise itself to its caller.
function isInsideAsyncFunction(node: Node): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current)) return hasAsyncModifier(current);
  }
  return false;
}

function isEmptyValue(expression: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(expression);
  const awaited = isInsideAsyncFunction(expression) ? (checker.getAwaitedType(type) ?? type) : type;
  return (awaited.flags & emptyValueFlags) !== 0;
}

function enclosingFunctionBody(node: Node): Block | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current))
      return 'body' in current && current.body && ts.isBlock(current.body) ? current.body : undefined;
  }
}

// A `finally` block that always returns or throws replaces whatever the try and catch blocks did.
function finallyAlwaysExits(statement: TryStatement): boolean {
  return (statement.finallyBlock?.statements ?? []).some(
    (inner) => ts.isReturnStatement(inner) || ts.isThrowStatement(inner),
  );
}

// Whether nothing runs after the statement before the function ends: it closes its block, or the branch or try block
// that does.
function endsFunctionBody(statement: Node, body: Block): boolean {
  let current: Node = statement;
  while (current !== body) {
    const parent: Node = current.parent;
    if (ts.isBlock(parent) && parent.statements.at(-1) !== current) return false;
    if (ts.isTryStatement(parent) && (parent.finallyBlock === current || finallyAlwaysExits(parent))) return false;
    const passesThrough =
      ts.isBlock(parent) || ts.isIfStatement(parent) || ts.isTryStatement(parent) || ts.isCatchClause(parent);
    if (!passesThrough) return false;
    current = parent;
  }
  return true;
}

function isEmptyTypeNode(node: TypeNode, unwrapPromise: boolean): boolean {
  if (node.kind === ts.SyntaxKind.UndefinedKeyword || node.kind === ts.SyntaxKind.VoidKeyword) return true;
  if (ts.isParenthesizedTypeNode(node)) return isEmptyTypeNode(node.type, unwrapPromise);
  if (ts.isUnionTypeNode(node)) return node.types.some((member) => isEmptyTypeNode(member, unwrapPromise));
  return (
    unwrapPromise &&
    ts.isTypeReferenceNode(node) &&
    ts.isIdentifier(node.typeName) &&
    node.typeName.text === 'Promise' &&
    node.typeArguments?.length === 1 &&
    isEmptyTypeNode(node.typeArguments[0], true)
  );
}

// A declared return type such as `Label | undefined` says falling off the end is the intended "no value" result.
// The annotation is read as written first: an unresolved `Label` makes the whole union `any`.
function declaredReturnAdmitsUndefined(statement: SwitchStatement, checker: CheckerAdapter): boolean {
  const owner = ts.findAncestor(statement.parent, ts.isFunctionLike);
  if (!owner?.type) return false;
  if (isEmptyTypeNode(owner.type, hasAsyncModifier(owner))) return true;
  const declared = checker.getTypeAtLocation(owner.type);
  const returned = hasAsyncModifier(owner) ? (checker.getAwaitedType(declared) ?? declared) : declared;
  const admitsEmpty = (type: TypeAdapter): boolean => (type.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Void)) !== 0;
  return admitsEmpty(returned) || (returned.isUnion() && (returned.types ?? []).some(admitsEmpty));
}

// The switch can be the last thing the function runs, so a value that matches no case leaves the function without a
// return value.
function fallsOffFunctionEnd(statement: SwitchStatement, checker: CheckerAdapter): boolean {
  const body = enclosingFunctionBody(statement);
  return (
    body !== undefined &&
    endsFunctionBody(statement, body) &&
    returnsValueWithin(statement, checker) &&
    !declaredReturnAdmitsUndefined(statement, checker)
  );
}

function isPlainAssignment(node: Node): node is BinaryExpression {
  return ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken;
}

// The variable declarations an assignment target writes, including those inside destructuring patterns and wrappers
// such as `(value)` or `value!`.
function assignedDeclarations(written: Node, checker: CheckerAdapter): Node[] {
  const target = unwrapExpression(written);
  if (ts.isIdentifier(target)) {
    const declaration = checker.getSymbolAtLocation(target)?.valueDeclaration;
    return declaration ? [declaration] : [];
  }
  if (ts.isShorthandPropertyAssignment(target)) {
    const declaration = checker.getShorthandAssignmentValueSymbol(target)?.valueDeclaration;
    return declaration ? [declaration] : [];
  }
  if (ts.isPropertyAssignment(target)) return assignedDeclarations(target.initializer, checker);
  if (ts.isSpreadAssignment(target) || ts.isSpreadElement(target))
    return assignedDeclarations(target.expression, checker);
  if (isPlainAssignment(target)) return assignedDeclarations(target.left, checker);
  if (ts.isObjectLiteralExpression(target))
    return target.properties.flatMap((property) => assignedDeclarations(property, checker));
  if (ts.isArrayLiteralExpression(target))
    return target.elements.flatMap((element) => assignedDeclarations(element, checker));
  return [];
}

function assignedWithin(statement: SwitchStatement, checker: CheckerAdapter): Set<Node> {
  const declarations = new Set<Node>();
  walkNodes(statement.caseBlock, (node) => {
    if (!isPlainAssignment(node)) return;
    for (const declaration of assignedDeclarations(node.left, checker)) declarations.add(declaration);
  });
  return declarations;
}

// Kinds are read when called: the native compiler numbers them differently and is selected after this module loads.
function isConditionalFlow(node: Node): boolean {
  return (
    ts.isIfStatement(node) ||
    ts.isConditionalExpression(node) ||
    ts.isForStatement(node) ||
    ts.isForInStatement(node) ||
    ts.isForOfStatement(node) ||
    ts.isWhileStatement(node) ||
    ts.isDoStatement(node) ||
    ts.isCaseClause(node) ||
    ts.isDefaultClause(node) ||
    ts.isTryStatement(node) ||
    ts.isCatchClause(node)
  );
}

function isShortCircuit(node: BinaryExpression): boolean {
  const kind = node.operatorToken.kind;
  return (
    kind === ts.SyntaxKind.AmpersandAmpersandToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken
  );
}

// The condition of an `if` or a ternary is evaluated on every path; only its branches are conditional.
function isConditionOf(statement: Node, child: Node): boolean {
  if (ts.isIfStatement(statement)) return statement.expression === child;
  return ts.isConditionalExpression(statement) && statement.condition === child;
}

// A default of an immediately called function runs when no argument, spread or not, can reach its parameter.
function alwaysUsesDefault(parameter: ParameterDeclaration, child: Node): boolean {
  const owner = parameter.parent;
  if (parameter.initializer !== child || (!ts.isArrowFunction(owner) && !ts.isFunctionExpression(owner))) return false;
  const invocation = ts.findAncestor(owner.parent, ts.isCallExpression);
  if (!invocation || inlineFunction(invocation.expression) !== owner) return false;
  // An explicit `this` parameter comes first and takes no argument.
  const [first] = owner.parameters;
  const hasThisParameter = !!first && ts.isIdentifier(first.name) && first.name.text === 'this';
  const position = owner.parameters.indexOf(parameter) - (hasThisParameter ? 1 : 0);
  return invocation.arguments.length <= position && !invocation.arguments.some(ts.isSpreadElement);
}

// Whether a node that runs with `root` (see forEachExecutedNode) runs on every path through it: not behind a branch,
// a loop, a short-circuit or a class.
function runsUnconditionally(node: Node, root: Node): boolean {
  for (let current = node; current !== root; current = current.parent) {
    const parent = current.parent;
    if (ts.isClassLike(parent)) return false;
    // A supplied argument can skip a default.
    if (ts.isParameter(parent) && !alwaysUsesDefault(parent, current)) return false;
    // `use?.(argument)` evaluates its arguments only when `use` is there.
    if (ts.isOptionalChain(parent) && parent.expression !== current) return false;
    if (isConditionalFlow(parent) && !isConditionOf(parent, current)) return false;
    if (ts.isBinaryExpression(parent) && parent.right === current && isShortCircuit(parent)) return false;
  }
  return true;
}

// `value = 1`, `(value) = 1` or `value! = 1`.
function isAssignmentTarget(identifier: Node): boolean {
  let target = identifier;
  while (unwrapExpression(target.parent) === identifier) target = target.parent;
  const parent = target.parent;
  return isPlainAssignment(parent) && parent.left === target;
}

// The declaration a read of the identifier resolves to. A declaration's own name is not a read, and a shorthand
// `{ value }` reads the variable `value` unless it sits in a destructuring target such as `({ value } = box)`.
function readDeclaration(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const parent = identifier.parent;
  if (ts.isVariableDeclaration(parent) && parent.name === identifier) return;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === identifier) {
    const isDestructuringTarget = ts.findAncestor(
      parent,
      (ancestor) => isPlainAssignment(ancestor) && isWithin(parent, ancestor.left),
    );
    return isDestructuringTarget ? undefined : checker.getShorthandAssignmentValueSymbol(parent)?.valueDeclaration;
  }
  return checker.getSymbolAtLocation(identifier)?.valueDeclaration;
}

// The arrow or non-generator function expression a callee spells out.
function inlineFunction(callee: Expression): ArrowFunction | FunctionExpression | undefined {
  const target = unwrapExpression(callee);
  if (ts.isArrowFunction(target) || (ts.isFunctionExpression(target) && !target.asteriskToken)) return target;
}

function invokedFunction(node: Node): ArrowFunction | FunctionExpression | undefined {
  return ts.isCallExpression(node) ? inlineFunction(node.expression) : undefined;
}

// A return leaves an invoked function; so does a throw from an async one, which only rejects its promise.
function leavesFunction(node: Node, owner: Node): boolean {
  return ts.isReturnStatement(node) || (ts.isThrowStatement(node) && hasAsyncModifier(owner));
}

function mayExit(statement: Statement, invoked: Node): boolean {
  let exits = false;
  walkNodes(statement, (node) => {
    exits ||= leavesFunction(node, invoked) && ts.findAncestor(node, ts.isFunctionLike) === invoked;
  });
  return exits;
}

// How a statement of an invoked function leaves the variable: every path through it assigns, some path can leave the
// function without assigning, or execution may reach the next statement still unassigned.
type PathOutcome = 'assigns' | 'exits' | 'continues';

function branchOutcome(statement: IfStatement, invoked: Node, assigns: (root: Node) => boolean): PathOutcome {
  if (assigns(statement.expression)) return 'assigns';
  const whenTrue = statementOutcome(statement.thenStatement, invoked, assigns);
  const whenFalse = statement.elseStatement ? statementOutcome(statement.elseStatement, invoked, assigns) : 'continues';
  if (whenTrue === 'exits' || whenFalse === 'exits') return 'exits';
  return whenTrue === whenFalse ? whenTrue : 'continues';
}

function statementOutcome(statement: Statement, invoked: Node, assigns: (root: Node) => boolean): PathOutcome {
  if (ts.isBlock(statement)) return sequenceOutcome(statement.statements, invoked, assigns);
  if (ts.isExpressionStatement(statement)) return assigns(statement.expression) ? 'assigns' : 'continues';
  if (ts.isVariableStatement(statement)) return assigns(statement.declarationList) ? 'assigns' : 'continues';
  if (ts.isReturnStatement(statement))
    return statement.expression && assigns(statement.expression) ? 'assigns' : 'exits';
  // A synchronous throw leaves the caller too, so no read follows that unassigned path.
  if (ts.isThrowStatement(statement)) return leavesFunction(statement, invoked) ? 'exits' : 'assigns';
  if (ts.isIfStatement(statement)) return branchOutcome(statement, invoked, assigns);
  return mayExit(statement, invoked) ? 'exits' : 'continues';
}

function sequenceOutcome(
  statements: Iterable<Statement>,
  invoked: Node,
  assigns: (root: Node) => boolean,
): PathOutcome {
  for (const statement of statements) {
    const outcome = statementOutcome(statement, invoked, assigns);
    if (outcome !== 'continues') return outcome;
  }
  return 'continues';
}

// Whether the node writes the declaration: an assignment, or a call of a function expression that assigns it on every
// path. `executed` holds what has run by the time the code after the enclosing statements does.
function writesDeclaration(node: Node, declaration: Node, executed: Set<Node>, checker: CheckerAdapter): boolean {
  if (isPlainAssignment(node)) return assignedDeclarations(node.left, checker).includes(declaration);
  const invoked = invokedFunction(node);
  if (!invoked) return false;
  const assigns = (root: Node): boolean => {
    let found = false;
    walkNodes(root, (inner) => {
      found ||=
        executed.has(inner) &&
        ts.findAncestor(inner.parent, ts.isFunctionLike) === invoked &&
        runsUnconditionally(inner, root) &&
        writesDeclaration(inner, declaration, executed, checker);
    });
    return found;
  };
  if (!ts.isBlock(invoked.body)) return assigns(invoked.body);
  return sequenceOutcome(invoked.body.statements, invoked, assigns) === 'assigns';
}

// The assignments through which a candidate supplies the value: itself, or those a called function expression runs.
function suppliedBy(candidate: Node, declaration: Node, executed: Set<Node>, checker: CheckerAdapter): Node[] {
  if (!writesDeclaration(candidate, declaration, executed, checker)) return [];
  const invoked = invokedFunction(candidate);
  if (!invoked) return [candidate];
  const assignments: Node[] = [];
  walkNodes(invoked.body, (node) => {
    if (executed.has(node) && isPlainAssignment(node) && writesDeclaration(node, declaration, executed, checker))
      assignments.push(node);
  });
  return assignments;
}

// Source order, except that a call or `new` evaluates its arguments before the body of the function expression it runs.
function runsBefore(read: Node, write: Node): boolean {
  const shared = ts.findAncestor(read, (ancestor) => isWithin(write, ancestor));
  if (shared && (ts.isCallExpression(shared) || ts.isNewExpression(shared)) && inlineFunction(shared.expression)) {
    const isReadInCallee = isWithin(read, shared.expression);
    if (isReadInCallee !== isWithin(write, shared.expression)) return !isReadInCallee;
  }
  return read.end <= write.pos;
}

// `<p>{note}</p>`: React renders an undefined child as nothing, so reading the unset value there is the intended
// "show nothing" case.
function isRenderedJsxChild(identifier: Node): boolean {
  const container = identifier.parent;
  return (
    ts.isJsxExpression(container) &&
    container.expression === identifier &&
    (ts.isJsxElement(container.parent) || ts.isJsxFragment(container.parent))
  );
}

// Whether the declaration has no value of its own and the code after the switch reads it before any assignment outside
// the switch is sure to supply one.
function leavesUnsetValueRead(
  declaration: Node,
  statement: SwitchStatement,
  body: Block,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name) || declaration.initializer) {
    return false;
  }
  if (!isWithin(declaration, body)) return false;
  // A type that admits undefined says the code already handles the unset case.
  const declaredType = checker.getTypeAtLocation(declaration.name);
  if ((declaredType.flags & undefinedAdmittingFlags) !== 0 || unionAdmitsUndefined(declaredType)) return false;
  const reads: Node[] = [];
  const executed = new Set<Node>();
  const writeCandidates: Node[] = [];
  const firstExitEnds = new Map<Node, number>();
  forEachExecutedNode(body, (node) => {
    executed.add(node);
    const owner = ts.findAncestor(node.parent, ts.isFunctionLike);
    if (owner && owner !== body.parent && leavesFunction(node, owner) && !firstExitEnds.has(owner))
      firstExitEnds.set(owner, node.end);
    // An exit from an invoked function can skip what follows it while execution continues after the call.
    const isSkippable = (): boolean =>
      !runsUnconditionally(node, body) ||
      Boolean(ts.findAncestor(node, (parent) => (firstExitEnds.get(parent) ?? Infinity) <= node.pos));
    const mayWrite = isPlainAssignment(node) || invokedFunction(node) !== undefined;
    if (mayWrite && !isWithin(node, statement.caseBlock) && !isSkippable()) writeCandidates.push(node);
    if (!ts.isIdentifier(node) || node.getStart() < statement.end || isAssignmentTarget(node)) return;
    // `typeof value` in a type position names the variable without reading it.
    if (ts.findAncestor(node, ts.isTypeQueryNode) || isRenderedJsxChild(node)) return;
    if (readDeclaration(node, checker) === declaration && !isSkippable()) reads.push(node);
  });
  // Judged after the walk, which has by then collected everything a candidate call runs.
  const writes = writeCandidates.flatMap((node) => suppliedBy(node, declaration, executed, checker));
  return reads.some((read) => writes.every((write) => runsBefore(read, write)));
}

function leavesVariableUnset(statement: SwitchStatement, checker: CheckerAdapter): boolean {
  const body = enclosingFunctionBody(statement);
  if (!body) return false;
  for (const declaration of assignedWithin(statement, checker)) {
    if (leavesUnsetValueRead(declaration, statement, body, checker)) return true;
  }
  return false;
}

function directArgumentValue(call: Node, index: number, property: string | undefined): Expression | undefined {
  if (!ts.isCallExpression(call) || call.arguments.some(ts.isSpreadElement)) return;
  const argument = call.arguments[index] && unwrapExpression(call.arguments[index]);
  if (!argument || !property) return argument;
  if (!ts.isObjectLiteralExpression(argument)) return;
  if (!argument.properties.every((entry) => ts.isPropertyAssignment(entry) || ts.isShorthandPropertyAssignment(entry)))
    return;
  for (const entry of [...argument.properties].reverse()) {
    if (!ts.isPropertyAssignment(entry) && !ts.isShorthandPropertyAssignment(entry)) return;
    const name = staticPropertyName(entry.name);
    if (name === undefined) return;
    if (name === property) return ts.isPropertyAssignment(entry) ? entry.initializer : entry.name;
  }
}

function isUnescapedCollection(
  reference: Identifier,
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
): boolean {
  const source = reference.getSourceFile();
  if (declaration.getSourceFile() !== source) return false;
  const statement = declaration.parent.parent;
  if (
    ts.isVariableStatement(statement) &&
    statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  let escaped = false;
  walkNodes(source, (node) => {
    if (escaped || !ts.isIdentifier(node) || node === reference || node.text !== reference.text) return;
    const parent = node.parent;
    if (ts.isExportSpecifier(parent) && (parent.propertyName ?? parent.name) === node) {
      escaped = true;
      return;
    }
    escaped = readDeclaration(node, checker) === declaration;
  });
  return !escaped;
}

// The declaration an imported binding names. Another module's `const list: readonly Member[]` cannot be changed
// through the import without a cast, so its literal elements are all the loop can yield.
function importedDeclaration(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const symbol = checker.getSymbolAtLocation(identifier);
  if (!symbol || !(symbol.flags & ts.SymbolFlags.Alias)) return;
  const declaration = checker.getAliasedSymbol(symbol).valueDeclaration;
  return declaration && declaration.getSourceFile() !== identifier.getSourceFile() ? declaration : undefined;
}

function iterationArgumentValues(value: Expression, checker: CheckerAdapter): readonly Expression[] | undefined {
  const identifier = unwrapExpression(value);
  if (!ts.isIdentifier(identifier)) return;
  const declaration = readDeclaration(identifier, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isVariableDeclarationList(declaration.parent))
    return;
  const bindings = declaration.parent;
  if (
    !(bindings.flags & ts.NodeFlags.Const) ||
    !ts.isForOfStatement(bindings.parent) ||
    bindings.parent.initializer !== bindings
  )
    return;
  let collection = unwrapExpression(bindings.parent.expression);
  if (ts.isIdentifier(collection)) {
    const imported = importedDeclaration(collection, checker);
    const declared = imported ?? readDeclaration(collection, checker);
    if (
      !declared ||
      !ts.isVariableDeclaration(declared) ||
      !declared.initializer ||
      !ts.isVariableDeclarationList(declared.parent) ||
      !(declared.parent.flags & ts.NodeFlags.Const) ||
      !declared.type ||
      !ts.isTypeOperatorNode(declared.type) ||
      declared.type.operator !== ts.SyntaxKind.ReadonlyKeyword ||
      (!imported && !isUnescapedCollection(collection, declared, checker))
    )
      return;
    collection = unwrapExpression(declared.initializer);
  }
  if (
    ts.isArrayLiteralExpression(collection) &&
    collection.elements.length > 0 &&
    collection.elements.every((element) => ts.isStringLiteralLike(element) || ts.isNumericLiteral(element))
  )
    return collection.elements;
}

function reachableMembers(
  statement: SwitchStatement,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): ReadonlySet<string> | undefined {
  const owner = ts.findAncestor(statement, ts.isFunctionLike);
  if (!owner || !ts.isFunctionDeclaration(owner) || !owner.name || !owner.body) return;
  if (
    !ts.isSourceFile(owner.parent) ||
    (owner.modifiers?.length &&
      owner.modifiers.some(
        (modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword || modifier.kind === ts.SyntaxKind.DefaultKeyword,
      ))
  )
    return;
  const name = owner.name;
  const body = owner.body;
  // File-local declarations in a script may have callers elsewhere. A named re-export also exposes the function.
  if (
    !sourceFile.statements.some(
      (node) =>
        ts.isImportDeclaration(node) ||
        ts.isExportDeclaration(node) ||
        (ts.canHaveModifiers(node) &&
          ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)),
    )
  )
    return;
  if (
    sourceFile.statements.some(
      (node) =>
        ts.isExportDeclaration(node) &&
        !node.moduleSpecifier &&
        node.exportClause &&
        ts.isNamedExports(node.exportClause) &&
        node.exportClause.elements.some((element) => (element.propertyName ?? element.name).text === name.text),
    )
  )
    return;

  const expression = unwrapExpression(statement.expression);
  const property = ts.isPropertyAccessExpression(expression) ? expression.name.text : undefined;
  const receiver = ts.isPropertyAccessExpression(expression) ? unwrapExpression(expression.expression) : expression;
  if (!ts.isIdentifier(receiver)) return;
  const parameter = readDeclaration(receiver, checker);
  const firstParameter = owner.parameters[0]?.name;
  const runtimeStart = firstParameter && ts.isIdentifier(firstParameter) && firstParameter.text === 'this' ? 1 : 0;
  const declarationIndex = owner.parameters.findIndex(
    (candidate) => candidate === parameter && !candidate.dotDotDotToken,
  );
  if (declarationIndex < runtimeStart) return;
  const index = declarationIndex - runtimeStart;
  // Outside a loop, a case runs after the switched value was read, so what it does with the receiver cannot change it.
  const isLooped = ts.findAncestor(statement, (node) =>
    node === body ? 'quit' : ts.isIterationStatement(node, false),
  );
  const runsAfterRead = (node: Node): boolean => !isLooped && isWithin(node, statement.caseBlock);
  const keys = new Set<string>();
  let unproven = false;
  walkNodes(sourceFile, (node) => {
    if (unproven || !ts.isIdentifier(node) || node === name || node === receiver) return;
    if (
      node.text === receiver.text &&
      isWithin(node, body) &&
      !runsAfterRead(node) &&
      readDeclaration(node, checker) === parameter
    ) {
      const accessed =
        ts.isPropertyAccessExpression(node.parent) && node.parent.expression === node ? node.parent : undefined;
      if (
        ts.isAssignmentTarget(node) ||
        (property && (!accessed || ts.isAssignmentTarget(accessed) || ts.isDeleteExpression(accessed.parent)))
      ) {
        unproven = true;
      }
    }
    if (node.text !== name.text || readDeclaration(node, checker) !== owner) return;
    const call = node.parent;
    const value = ts.isCallExpression(call) && call.expression === node && directArgumentValue(call, index, property);
    if (!value) {
      unproven = true;
      return;
    }
    for (const actual of iterationArgumentValues(value, checker) ?? [value]) {
      const type = checker.getTypeAtLocation(actual);
      const single = literalMember(type);
      const members = single ? [single] : literalMembers(type);
      if (!members || (type.isUnion() && type.types?.length !== members.length)) {
        unproven = true;
        return;
      }
      for (const { key } of members) keys.add(key);
    }
  });
  return !unproven && keys.size ? keys : undefined;
}

function checkSwitch(
  statement: SwitchStatement,
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
): Finding | undefined {
  if (statement.caseBlock.clauses.some(ts.isDefaultClause)) return;
  const members = literalMembers(checker.getTypeAtLocation(statement.expression));
  const covered = members && coveredKeys(statement, checker);
  if (!members || !covered || statementsOf(statement.caseBlock.clauses).length === 0) return;
  const uncovered = members.filter((member) => !covered.has(member.key));
  if (!uncovered.length) return;
  if (!fallsOffFunctionEnd(statement, checker) && !leavesVariableUnset(statement, checker)) return;
  const reachable = reachableMembers(statement, sourceFile, checker);
  const missing = reachable ? uncovered.filter(({ key }) => reachable.has(key)) : uncovered;
  if (!missing.length) return;
  sortMissingCases(missing);
  const position = sourceFile.getLineAndCharacterOfPosition(statement.getStart(sourceFile));
  return {
    file,
    line: position.line + 1,
    column: position.character + 1,
    ruleId: 'switch-not-exhaustive',
    message: `This switch has no case for ${missing.map((member) => member.label).join(', ')} and no default, so that value leaves the result undefined. Add the missing cases, or a default that throws.`,
  };
}

function checkSwitchExhaustive(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!sourceFile.text.includes('switch') || isIgnoredSource(sourceFile, file)) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    if (!ts.isSwitchStatement(node)) return;
    const finding = checkSwitch(node, sourceFile, file, checker);
    if (finding) findings.push(finding);
  });
  return findings;
}

export { checkSwitchExhaustive };
