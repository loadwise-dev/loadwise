// Property reads that run project code: a getter (`get value() { return input; }`) and a field a
// class constructor assigns (`this.input = input`) on an instance created in view (`new Box(x)`).
import { stripExpression as strip } from '../bindings.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isProjectSource, returnedExpressions } from './summaries.js';
import { declarationOf } from './trace-nodes.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  ConstructorDeclaration,
  Expression,
  Identifier,
  NewExpression,
  Node,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, TaintInstance } from '../../shared/types.js';

/** An expression that can hold the field's value; with `inConstructor`, read inside that constructor. */
export interface FieldInput {
  expression: Expression;
  inConstructor?: ConstructorDeclaration;
}

/** The project getter an access calls, and the instance its `this` refers to when created in view. */
export interface AccessorRead {
  returned?: readonly Expression[];
  fieldInputs?: readonly FieldInput[];
  instance?: TaintInstance;
}

function classOf(node: Node): ClassLikeDeclaration | undefined {
  return ts.isClassDeclaration(node) || ts.isClassExpression(node) ? node : undefined;
}

// `new Box(x)` or a const bound to it: the instance whose class is `classNode`.
function creationOf(
  receiver: Expression,
  classNode: ClassLikeDeclaration,
  checker: CheckerAdapter,
): NewExpression | undefined {
  let node: Expression | undefined = strip(receiver);
  if (ts.isIdentifier(node)) {
    const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
      return;
    if (!onlyReadsMembers(declaration, checker)) return;
    node = strip(declaration.initializer);
  }
  if (!node || !ts.isNewExpression(node)) return;
  let symbol = checker.getSymbolAtLocation(node.expression);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  return declaration === classNode ? node : undefined;
}

const membersOnlyRead = new WeakMap<VariableDeclaration, boolean>();

// Whether every use of the instance variable reads or calls one of its members. A write such as
// `box.value = 'ls'`, or passing `box` where other code can write it, would replace what the
// constructor stored, so such an instance, or an exported one, is not treated as created in view.
function onlyReadsMembers(declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  const cached = membersOnlyRead.get(declaration);
  if (cached !== undefined) return cached;
  const name = declaration.name;
  const scope = ts.findAncestor(declaration.parent, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  const exported = ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export;
  let readsOnly = ts.isIdentifier(name) && scope !== undefined && !exported;
  if (readsOnly && scope && ts.isIdentifier(name)) {
    (function visit(node: Node): void {
      if (!readsOnly) return;
      if (
        ts.isIdentifier(node) &&
        node !== name &&
        node.text === name.text &&
        declarationOf(node, checker) === declaration
      )
        readsOnly = isMemberRead(node);
      ts.forEachChild(node, visit);
    })(scope);
  }
  membersOnlyRead.set(declaration, readsOnly);
  return readsOnly;
}

function isMemberRead(identifier: Identifier): boolean {
  const access = identifier.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== identifier) return false;
  const user = access.parent;
  if (ts.isBinaryExpression(user)) return user.left !== access || !ts.isAssignmentOperator(user.operatorToken.kind);
  if (ts.isPrefixUnaryExpression(user) || ts.isPostfixUnaryExpression(user))
    return user.operator !== ts.SyntaxKind.PlusPlusToken && user.operator !== ts.SyntaxKind.MinusMinusToken;
  return !ts.isDeleteExpression(user) && !isDestructuringTarget(access);
}

// `[box.value] = values`, `({ name: box.value } = record)` or `for (box.value of values)`.
function isDestructuringTarget(node: Node): boolean {
  let target = node;
  while (
    ts.isArrayLiteralExpression(target.parent) ||
    ts.isObjectLiteralExpression(target.parent) ||
    ts.isSpreadElement(target.parent) ||
    (ts.isPropertyAssignment(target.parent) && target.parent.initializer === target)
  )
    target = target.parent;
  const user = target.parent;
  if (ts.isForOfStatement(user) || ts.isForInStatement(user)) return user.initializer === target;
  return (
    target !== node &&
    ts.isBinaryExpression(user) &&
    user.left === target &&
    user.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

function isThisField(node: Node, name: string): node is PropertyAccessExpression {
  return (
    ts.isPropertyAccessExpression(node) && node.expression.kind === ts.SyntaxKind.ThisKeyword && node.name.text === name
  );
}

function isBuiltinFunctionBind(callee: PropertyAccessExpression, checker?: CheckerAdapter): boolean {
  if (!checker) return false;
  const declarations = checker.getSymbolAtLocation(callee.name)?.declarations;
  if (declarations?.some((declaration) => !declaration.getSourceFile().isDeclarationFile)) return false;
  const receiverType = checker.getTypeAtLocation(callee.expression);
  return (
    (receiverType.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) !== 0 ||
    receiverType.getCallSignatures().length > 0
  );
}

// `this.m = this.m.bind(this)`: rebinding a method via `Function.prototype.bind` keeps the value,
// so the `this` it passes does not let other code replace fields; the assignment only writes `m`.
function boundThisFieldName(call: CallExpression, checker?: CheckerAdapter): string | undefined {
  const callee = strip(call.expression);
  const assignment = call.parent;
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.name.text !== 'bind' ||
    callee.expression.kind === ts.SyntaxKind.ThisKeyword
  )
    return;
  const receiver = strip(callee.expression);
  if (!ts.isPropertyAccessExpression(receiver) || receiver.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.right !== call ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !isThisField(strip(assignment.left), receiver.name.text)
  )
    return;
  return isBuiltinFunctionBind(callee, checker) ? receiver.name.text : undefined;
}

// A write to `this.name`: a plain assignment stores `value`; a compound assignment (`this.name
// &&= 'ls'`) or an update (`this.name++`) stores something other than its operand, so it has none,
// and neither does a destructuring target or a call given `this` (`Object.assign(this, patch)`).
function thisFieldWrite(node: Node, name: string, checker?: CheckerAdapter): { value?: Expression } | undefined {
  if (isThisField(node, name) && isDestructuringTarget(node)) return {};
  if (
    (ts.isCallExpression(node) || ts.isNewExpression(node)) &&
    !(ts.isCallExpression(node) && boundThisFieldName(node, checker) !== undefined) &&
    node.arguments?.some((argument) => strip(argument).kind === ts.SyntaxKind.ThisKeyword)
  )
    return {};
  if (
    ts.isBinaryExpression(node) &&
    ts.isCallExpression(node.right) &&
    boundThisFieldName(node.right, checker) === name
  )
    return;
  if (
    ts.isBinaryExpression(node) &&
    ts.isAssignmentOperator(node.operatorToken.kind) &&
    isThisField(strip(node.left), name)
  )
    return { value: node.operatorToken.kind === ts.SyntaxKind.EqualsToken ? node.right : undefined };
  const updated =
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
    isThisField(strip(node.operand), name);
  return updated ? {} : undefined;
}

// Every write to `this.name` in the class's own methods. A nested class or non-arrow function has
// its own `this`; a write inside an arrow is `deferred`, as it runs only if the arrow is called.
function thisWrites(classNode: ClassLikeDeclaration, name: string, checker?: CheckerAdapter) {
  const writes: { node: Node; value?: Expression; member: Node; topLevel: boolean; deferred: boolean }[] = [];
  for (const member of classNode.members) {
    (function visit(node: Node, deferred: boolean): void {
      if (node !== member && (classOf(node) || (ts.isFunctionLike(node) && !ts.isArrowFunction(node)))) return;
      const inArrow = deferred || ts.isArrowFunction(node);
      const write = thisFieldWrite(node, name, checker);
      if (write) {
        const statement = node.parent;
        const topLevel =
          ts.isExpressionStatement(statement) && ts.isBlock(statement.parent) && statement.parent.parent === member;
        writes.push({ node, value: write.value, member, topLevel, deferred: inArrow });
      }
      ts.forEachChild(node, (child) => visit(child, inArrow));
    })(member, false);
  }
  return writes;
}

// What a constructor stores in `this.name`: a parameter property, a field initializer, or writes
// in the constructor body. A write in any other method can replace it after construction, so the
// field is then left untraced, as it is when an arrow that may run later writes it, or when a
// compound assignment or update writes it. The last unconditional constructor write replaces
// everything stored before it, and a branch the creating call disables stores nothing. With
// `readAt` inside a constructor write's value (`this.name = this.name.trim()`), only what was
// stored before that write counts.
function instanceFieldInputs(
  instance: TaintInstance,
  name: string,
  readAt?: Node,
  checker?: CheckerAdapter,
): readonly FieldInput[] {
  const { classNode } = instance;
  const constructor = classNode.members.find(
    (member): member is ConstructorDeclaration => ts.isConstructorDeclaration(member) && member.body !== undefined,
  );
  const allWrites = thisWrites(classNode, name, checker);
  if (allWrites.some((write) => write.member !== constructor || write.deferred || !write.value)) return [];
  const reading = readAt
    ? allWrites.findIndex(({ value }) => value && value.pos <= readAt.pos && readAt.end <= value.end)
    : -1;
  const writes = (reading === -1 ? allWrites : allWrites.slice(0, reading)).filter(
    (write) => !constructor || !disabledFor(write.node, constructor, instance.creation),
  );
  const constructorInputs = (from: number) =>
    writes
      .slice(from)
      .flatMap((write): FieldInput[] => (write.value ? [{ expression: write.value, inConstructor: constructor }] : []));
  const lastUnconditional = writes.findLastIndex((write) => write.topLevel);
  if (lastUnconditional !== -1) return constructorInputs(lastUnconditional);
  const inputs: FieldInput[] = [];
  for (const member of classNode.members) {
    if (
      ts.isPropertyDeclaration(member) &&
      !(ts.getCombinedModifierFlags(member) & ts.ModifierFlags.Static) &&
      member.name.getText() === name &&
      member.initializer
    )
      inputs.push({ expression: member.initializer });
  }
  const parameterIndex =
    constructor?.parameters.findIndex(
      (parameter) =>
        ts.isParameterPropertyDeclaration(parameter, constructor) &&
        ts.isIdentifier(parameter.name) &&
        parameter.name.text === name,
    ) ?? -1;
  const argument = instance.creation.arguments?.[parameterIndex];
  if (argument && !instance.creation.arguments?.slice(0, parameterIndex + 1).some(ts.isSpreadElement))
    inputs.push({ expression: argument });
  return [...inputs, ...constructorInputs(0)];
}

// `if (flag) this.value = raw` after `new Box(input, false)`: a branch on a boolean constructor
// parameter that the creating call set to the literal that skips it cannot run for this instance.
function disabledFor(write: Node, constructor: ConstructorDeclaration, creation: NewExpression): boolean {
  for (let child = write, parent = write.parent; parent !== constructor; child = parent, parent = parent.parent) {
    if (!ts.isIfStatement(parent) || child === parent.expression) continue;
    const condition = literalCondition(parent.expression, constructor, creation);
    if (condition !== undefined && condition !== (child === parent.thenStatement)) return true;
  }
  return false;
}

// The value of `flag` or `!flag` when `flag` is a constructor parameter the body never rebinds and
// the creating call passed `true` or `false` for it.
function literalCondition(
  condition: Expression,
  constructor: ConstructorDeclaration,
  creation: NewExpression,
): boolean | undefined {
  const node = strip(condition);
  if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = literalCondition(node.operand, constructor, creation);
    return operand === undefined ? undefined : !operand;
  }
  if (!ts.isIdentifier(node)) return;
  const index = constructor.parameters.findIndex(
    (parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === node.text,
  );
  const list = creation.arguments ?? [];
  const body = constructor.body;
  if (index === -1 || !body || list.slice(0, index + 1).some(ts.isSpreadElement) || rebinds(body, node.text)) return;
  const argument = list[index] && strip(list[index]);
  if (argument?.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (argument?.kind === ts.SyntaxKind.FalseKeyword) return false;
}

// Whether a nested function declares its own `name` (parameter, own name, `var`, or a declaration
// directly in its body), so every use of the name inside it refers to that binding, not the outer one.
function shadows(fn: Node, name: string): boolean {
  if (!ts.isFunctionLike(fn)) return false;
  if ((ts.isFunctionExpression(fn) || ts.isFunctionDeclaration(fn)) && fn.name?.text === name) return true;
  if (fn.parameters.some((parameter) => bindsName(parameter.name, name))) return true;
  const body = 'body' in fn ? fn.body : undefined;
  if (!body || !ts.isBlock(body)) return false;
  let declared = false;
  (function visit(node: Node, direct: boolean): void {
    if (declared) return;
    if (node !== body && ts.isFunctionLike(node)) {
      declared = direct && ts.isFunctionDeclaration(node) && node.name?.text === name;
      return;
    }
    if (ts.isVariableDeclaration(node)) {
      const isVar = !(node.parent.flags & ts.NodeFlags.BlockScoped);
      if ((isVar || direct) && bindsName(node.name, name)) declared = true;
    }
    if (ts.isClassDeclaration(node) && direct && node.name?.text === name) declared = true;
    const keepsScope =
      node === body || (direct && (ts.isVariableStatement(node) || ts.isVariableDeclarationList(node)));
    ts.forEachChild(node, (child) => visit(child, keepsScope));
  })(body, true);
  return declared;
}

function bindsName(binding: Node, name: string): boolean {
  if (ts.isIdentifier(binding)) return binding.text === name;
  if (!ts.isObjectBindingPattern(binding) && !ts.isArrayBindingPattern(binding)) return false;
  return binding.elements.some((element) => ts.isBindingElement(element) && bindsName(element.name, name));
}

// The parts of a shadowing function that still run in the enclosing scope: a computed method key
// and decorators. Parameter defaults are visited too, conservatively (a miss only bails out).
function visitOuterParts(fn: Node, visit: (node: Node) => void): void {
  if (ts.isMethodDeclaration(fn) || ts.isGetAccessorDeclaration(fn) || ts.isSetAccessorDeclaration(fn)) {
    if (ts.isComputedPropertyName(fn.name)) visit(fn.name);
  }
  if (ts.canHaveDecorators(fn)) ts.getDecorators(fn)?.forEach(visit);
  if (ts.isFunctionLike(fn)) {
    for (const parameter of fn.parameters) if (parameter.initializer) visit(parameter.initializer);
  }
}

// Whether the constructor body assigns `name` or declares another binding with that name. A nested
// function that declares its own `name` is skipped except for the parts that run in the
// constructor's scope: its body cannot touch the constructor's binding.
function rebinds(body: Node, name: string): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (node !== body && shadows(node, name)) {
      visitOuterParts(node, visit);
      return;
    }
    const parent = node.parent;
    if (ts.isIdentifier(node) && node.text === name) {
      const declared =
        (ts.isVariableDeclaration(parent) ||
          ts.isParameter(parent) ||
          ts.isBindingElement(parent) ||
          ts.isFunctionDeclaration(parent) ||
          ts.isClassDeclaration(parent)) &&
        parent.name === node;
      const assigned =
        (ts.isBinaryExpression(parent) && parent.left === node && ts.isAssignmentOperator(parent.operatorToken.kind)) ||
        ((ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent)) &&
          (parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken)) ||
        isDestructuringTarget(node);
      found = declared || assigned;
    }
    ts.forEachChild(node, visit);
  })(body);
  return found;
}

// The class that declares a member: a getter or field sits in the class body, a parameter property
// in its constructor, and a JavaScript `this.name = value` field inside one of its methods.
function declaringClass(declaration: Node): ClassLikeDeclaration | undefined {
  if (ts.isParameter(declaration)) return classOf(declaration.parent.parent);
  if (isThisAssignment(declaration)) return enclosingClass(declaration);
  return classOf(declaration.parent);
}

// A JavaScript field declared by `this.name = value`: the binder records the assignment or its
// left side.
function isThisAssignment(declaration: Node): boolean {
  const target = ts.isBinaryExpression(declaration) ? declaration.left : declaration;
  return ts.isPropertyAccessExpression(target) && target.expression.kind === ts.SyntaxKind.ThisKeyword;
}

// The class whose `this` a node sees, past arrows but not past a `function`, which has its own.
function enclosingClass(node: Node): ClassLikeDeclaration | undefined {
  for (let current = node.parent; current; current = current.parent) {
    const classNode = classOf(current);
    if (classNode) return classNode;
    if (ts.isFunctionDeclaration(current) || ts.isFunctionExpression(current)) return;
  }
}

// The project getter or constructor-assigned field that `access` reads, or undefined when the
// property is plain data or declared outside the project.
export function accessorRead(access: PropertyAccessExpression, checker: CheckerAdapter): AccessorRead | undefined {
  const declarations = checker.getSymbolAtLocation(access.name)?.declarations ?? [];
  const getter = declarations.find((node) => ts.isGetAccessorDeclaration(node));
  const declaration = getter ?? (declarations.length === 1 ? declarations[0] : undefined);
  if (!declaration || !isProjectSource(declaration.getSourceFile())) return;
  const classNode = declaringClass(declaration);
  const creation = classNode && creationOf(access.expression, classNode, checker);
  const instance = classNode && creation ? { classNode, creation } : undefined;
  if (getter) {
    if (!classNode && !ts.isObjectLiteralExpression(getter.parent)) return;
    return { returned: returnedExpressions(getter) ?? [], instance };
  }
  if (!instance) return;
  if (ts.isPropertyDeclaration(declaration) || ts.isParameter(declaration) || isThisAssignment(declaration))
    return { fieldInputs: instanceFieldInputs(instance, access.name.text, undefined, checker), instance };
}

// `this.name` inside the class of the instance being read.
export function thisFieldRead(
  access: PropertyAccessExpression,
  instance: TaintInstance | undefined,
  checker?: CheckerAdapter,
) {
  if (!instance || access.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  return enclosingClass(access) === instance.classNode
    ? instanceFieldInputs(instance, access.name.text, access, checker)
    : undefined;
}
