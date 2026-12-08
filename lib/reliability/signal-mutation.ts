// Signal and reactive-property values mutated in place: Solid `items().push(x)`, Angular `this.items().push(x)` and
// Lit `this.items.push(x)` on a `@state`/`@property` field. Each framework compares the old and new value by
// reference, so the change is never rendered unless a fresh value is written or an update is requested.
import { ts } from '../performance/engine/compiler.js';
import { importedFrom } from '../security/bindings.js';
import { enclosingFunction } from '../shared/analysis/ast-helpers.js';
import {
  angularFactory,
  angularSignalCall,
  declarationOf,
  getterCallee,
  mutatingMethods,
  solidSignalBinding,
} from './signal-sources.js';
import { findingAt, isAssignmentOperator } from './source-helpers.js';
import type {
  CallExpression,
  Decorator,
  Expression,
  Node,
  PostfixUnaryExpression,
  PrefixUnaryExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

type MutationRule = 'angular-signal-mutated-in-place' | 'lit-state-mutated-in-place' | 'solid-signal-mutated-in-place';

interface Mutation {
  site: Node;
  receiver: Expression;
  // Set for a method call such as `push` or `add`, which only mutates when the value is a collection.
  method?: string;
}

interface ReactiveTarget {
  ruleId: MutationRule;
  // The declaration behind the signal or field, which a later write to it is matched against.
  declaration: Node;
  // The declaration of the paired Solid setter.
  setter?: Node;
  // The value the signal or field starts with.
  initial?: Expression;
}

const litDecoratorModule =
  /^(?:lit|lit-element|@lit\/reactive-element)(?:\/decorators(?:\.js|\/(?:state|property)\.js)?)?$/;
const litReactiveDecorators = new Set(['state', 'property']);
const collectionTypeNames = new Set(['Map', 'Set', 'WeakMap', 'WeakSet']);
// Methods that run before the next render applies, so a change made there is still rendered.
const beforeRenderMethods: Record<MutationRule, ReadonlySet<string>> = {
  'angular-signal-mutated-in-place': new Set(['constructor', 'ngOnChanges', 'ngOnInit']),
  'lit-state-mutated-in-place': new Set(['constructor', 'willUpdate', 'update']),
  'solid-signal-mutated-in-place': new Set(),
};

const messages: Record<MutationRule, string> = {
  'angular-signal-mutated-in-place':
    'mutates the value held by an Angular signal in place, and the signal compares values by reference, so nothing that reads it is notified. Write a new value with `.set()` or `.update(items => [...items, item])`.',
  'lit-state-mutated-in-place':
    'mutates a Lit reactive property in place, and Lit compares the old and new value by reference, so the element does not re-render. Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()`.',
  'solid-signal-mutated-in-place':
    'mutates the value held by a Solid signal in place, and the signal compares values by reference, so nothing that reads it updates. Set a new value (`setItems([...items(), item])`), or use a store.',
};

function isIncrementOrDecrement(node: Node): node is PrefixUnaryExpression | PostfixUnaryExpression {
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return false;
  return node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
}

function mutationOf(node: Node): Mutation | undefined {
  if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
    const callee = node.expression;
    const method = callee.name.text;
    return mutatingMethods.has(method) ? { site: node, receiver: callee.expression, method } : undefined;
  }
  let target: Expression | undefined;
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) target = node.left;
  else if (ts.isDeleteExpression(node)) target = node.expression;
  else if (isIncrementOrDecrement(node)) target = node.operand;
  const access = target && ts.skipOuterExpressions(target);
  if (access && (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)))
    return { site: node, receiver: access.expression };
}

// Signals created with options may set `equals: false` (Solid) or a custom `equal` (Angular).
function solidTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const callee = getterCallee(receiver);
  const binding =
    callee && ts.isIdentifier(callee) ? solidSignalBinding(declarationOf(callee, checker), checker) : undefined;
  if (binding?.index !== 0 || binding.call.arguments.length > 1) return;
  return {
    ruleId: 'solid-signal-mutated-in-place',
    declaration: binding.pattern.elements[0],
    setter: binding.pattern.elements[1],
    initial: binding.call.arguments[0],
  };
}

function angularTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const call = angularSignalCall(receiver, checker);
  const callee = getterCallee(receiver);
  const declaration = callee && declarationOf(callee, checker);
  if (!call || !declaration || angularFactory(call, checker) !== 'signal' || call.arguments.length > 1) return;
  return { ruleId: 'angular-signal-mutated-in-place', declaration, initial: call.arguments[0] };
}

function isLitReactiveDecorator(decorator: Decorator, checker: CheckerAdapter): boolean {
  const expression = ts.skipOuterExpressions(decorator.expression);
  if (!ts.isCallExpression(expression)) return false;
  const binding = importedFrom(ts.skipOuterExpressions(expression.expression), checker);
  if (!binding?.exported || !litDecoratorModule.test(binding.module) || !litReactiveDecorators.has(binding.exported))
    return false;
  // A custom `hasChanged` may compare contents instead of references.
  const options = expression.arguments[0];
  const hasCustomCheck =
    options &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) => property.name?.getText() === 'hasChanged');
  return !hasCustomCheck;
}

function litTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const field = ts.skipOuterExpressions(receiver);
  if (!ts.isPropertyAccessExpression(field) || field.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  const declaration = declarationOf(field.name, checker);
  if (!declaration || !ts.isPropertyDeclaration(declaration)) return;
  const decorators = ts.canHaveDecorators(declaration) ? ts.getDecorators(declaration) : undefined;
  if (!decorators?.some((decorator) => isLitReactiveDecorator(decorator, checker))) return;
  return { ruleId: 'lit-state-mutated-in-place', declaration, initial: declaration.initializer };
}

// The type says array, Map or Set; without a type, the starting value does: `[]`, `new Map()`.
function holdsCollection(receiver: Expression, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(receiver);
  if (!(type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown))) {
    const name = type.getSymbol()?.name;
    return checker.isArrayType(type) || (name !== undefined && collectionTypeNames.has(name));
  }
  const initial = target.initial && ts.skipOuterExpressions(target.initial);
  if (!initial) return false;
  if (ts.isArrayLiteralExpression(initial)) return true;
  return (
    ts.isNewExpression(initial) &&
    ts.isIdentifier(initial.expression) &&
    collectionTypeNames.has(initial.expression.text)
  );
}

function reactiveTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  return solidTarget(receiver, checker) ?? angularTarget(receiver, checker) ?? litTarget(receiver, checker);
}

function isCallOf(node: Node, declaration: Node, checker: CheckerAdapter): boolean {
  const callee = getterCallee(node);
  return Boolean(callee && declarationOf(callee, checker) === declaration);
}

// The member a call or access names on `this` or a plain identifier, resolved to its declaration.
function declarationNamed(expression: Expression, checker: CheckerAdapter): Node | undefined {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) return declarationOf(target, checker);
  if (ts.isPropertyAccessExpression(target) && target.expression.kind === ts.SyntaxKind.ThisKeyword)
    return declarationOf(target.name, checker);
}

// A write after the mutation that hands the framework a new value, or asks it to render anyway.
function notifies(node: Node, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  if (target.ruleId === 'lit-state-mutated-in-place') {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
      return declarationNamed(node.left, checker) === target.declaration;
    return (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.expression.kind === ts.SyntaxKind.ThisKeyword &&
      node.expression.name.text === 'requestUpdate'
    );
  }
  if (!ts.isCallExpression(node)) return false;
  const writesFresh = (call: CallExpression) =>
    call.arguments.length > 0 && !isCallOf(call.arguments[0], target.declaration, checker);
  if (target.setter) return declarationNamed(node.expression, checker) === target.setter && writesFresh(node);
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || declarationNamed(callee.expression, checker) !== target.declaration)
    return false;
  return callee.name.text === 'update' || (callee.name.text === 'set' && writesFresh(node));
}

function isBeforeRender(owner: Node, target: ReactiveTarget): boolean {
  const name = ts.isConstructorDeclaration(owner)
    ? 'constructor'
    : ts.isMethodDeclaration(owner) && owner.name.getText();
  if (name && beforeRenderMethods[target.ruleId].has(name)) return true;
  // Solid: code in the function that creates the signal runs once, before the first render reads it.
  return target.setter !== undefined && enclosingFunction(target.declaration) === owner;
}

function isReported(mutation: Mutation, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  if (mutation.method && !holdsCollection(mutation.receiver, target, checker)) return false;
  const owner = enclosingFunction(mutation.site);
  if (!owner || isBeforeRender(owner, target)) return false;
  let notified = false;
  const visit = (node: Node): void => {
    if (notified) return;
    if (node.pos >= mutation.site.end && notifies(node, target, checker)) notified = true;
    else ts.forEachChild(node, visit);
  };
  visit(owner);
  return !notified;
}

const frameworkMarkers = /solid-js|@angular\/core|lit/;

function checkSignalMutations(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!frameworkMarkers.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  const visit = (node: Node): void => {
    const mutation = mutationOf(node);
    const target = mutation && reactiveTarget(mutation.receiver, checker);
    if (mutation && target && isReported(mutation, target, checker)) {
      const subject = mutation.receiver.getText(sourceFile);
      findings.push(
        findingAt(sourceFile, file, mutation.site, target.ruleId, `\`${subject}\` ${messages[target.ruleId]}`),
      );
    }
    ts.forEachChild(node, visit);
  };
  visit(sourceFile);
  return findings;
}

export { checkSignalMutations };
