import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  immediateInvocation,
  isUnshadowedGlobal,
  memberAccess,
  staticPropertyName,
} from '../shared/analysis/ast-semantics.js';
import { ts } from '../shared/analysis/compiler.js';
import { assignmentTargetNames, memberPath } from '../shared/analysis/binding-names.js';
import { isProjectFunction } from '../shared/analysis/function-syntax.js';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';
import { isAsync, isAwaitedAsyncInvocation } from './callback-completion.js';
import type { AccessExpression } from './source-helpers.js';
import { isAccess, isAssignmentOperator } from './source-helpers.js';
import { isValidatingCall } from './json-cast.js';
import type { Block, CallExpression, Expression, Node, SourceFile, Statement, VariableDeclaration } from 'typescript';

function normalized(text: string): string {
  return text.replaceAll(/\s+/g, '').replaceAll('?.', '.');
}

const throwingMethods = new Set(['parse', 'assert', 'assertEquals', 'validateSync']);
const awaitedMethods = new Set([...throwingMethods, 'parseAsync', 'validateAsync']);
const errorReturningMethods = new Set(['validate']);

// A visible schema transformation guarantees the shape of its result, not the original input.
function transformsInput(receiver: Expression, checker: CheckerAdapter): boolean {
  let schema = ts.skipOuterExpressions(receiver);
  if (ts.isIdentifier(schema)) schema = constInitializer(schema, checker) ?? schema;
  while (ts.isCallExpression(schema)) {
    const method = memberAccess(ts.skipOuterExpressions(schema.expression));
    if (!method) return false;
    if (method.name === 'transform' || method.name === 'preprocess') return true;
    schema = ts.skipOuterExpressions(method.receiver);
  }
  return false;
}

function validatorInput(
  value: Expression,
  methods: ReadonlySet<string>,
  checker: CheckerAdapter,
): Expression | undefined {
  const expression = ts.skipOuterExpressions(value);
  const awaited = ts.isAwaitExpression(expression);
  const call = awaited ? ts.skipOuterExpressions(expression.expression) : expression;
  if (!ts.isCallExpression(call) || call.questionDotToken) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.questionDotToken) return;
  const accepted = awaited && methods === throwingMethods ? awaitedMethods : methods;
  if (!accepted.has(callee.name.text) || !isValidatingCall(call, checker)) return;
  if (transformsInput(callee.expression, checker)) return;
  // A locally implemented method can simply return its input. Its name supplies no validation contract.
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || isProjectFunction(declaration)) return;
  return call.arguments[0];
}

// An error-returning validator succeeds only after the caller rejects its error.
function rememberValidationError(
  declaration: VariableDeclaration,
  errors: Map<string, Expression>,
  checker: CheckerAdapter,
): void {
  const { name, initializer } = declaration;
  if (!initializer || !isConstDeclaration(declaration) || !ts.isObjectBindingPattern(name)) return;
  const input = validatorInput(initializer, errorReturningMethods, checker);
  if (!input) return;
  for (const element of name.elements) {
    const property = element.propertyName ?? element.name;
    if (ts.isIdentifier(property) && property.text === 'error' && ts.isIdentifier(element.name))
      errors.set(element.name.text, input);
  }
}

interface ValidationHistory {
  checks: { input: Expression; end: number }[];
  next: number;
}

// Reads arrive in source order, so each check is advanced past at most once.
function latestInput(history: ValidationHistory | undefined, position: number): Expression | undefined {
  if (!history) return;
  const { checks } = history;
  while (history.next < checks.length && checks[history.next].end <= position) history.next++;
  return checks[history.next - 1]?.input;
}

function writtenTarget(node: Node, checker: CheckerAdapter): Expression | undefined {
  if (ts.isCallExpression(node) && node.arguments.length >= 2) {
    const method = memberAccess(ts.skipOuterExpressions(node.expression));
    if (method?.name === 'assign' && isUnshadowedGlobal(ts.skipOuterExpressions(method.receiver), 'Object', checker))
      return node.arguments[0];
  }
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) return node.left;
  if (ts.isDeleteExpression(node)) return node.expression;
  if ((ts.isForOfStatement(node) || ts.isForInStatement(node)) && !ts.isVariableDeclarationList(node.initializer))
    return node.initializer;
  if (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) {
    if (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
      return node.operand;
  }
}

// An unknown computed key can replace any member of its owner. A literal key
// inferred for a const binding lets unrelated siblings keep their validation.
function computedWritePath(target: Expression, checker: CheckerAdapter): string | undefined {
  let current = ts.skipOuterExpressions(target);
  const members: string[] = [];
  while (isAccess(current)) {
    const key = ts.isPropertyAccessExpression(current)
      ? current.name.text
      : checker.getTypeAtLocation(current.argumentExpression).value;
    if (typeof key === 'string' || typeof key === 'number') members.push(String(key));
    else members.length = 0;
    current = ts.skipOuterExpressions(current.expression);
  }
  if (ts.isIdentifier(current)) return [current.text, ...members.reverse()].join('.');
}

// Object.assign writes only its first argument. Known literal keys leave unrelated fields intact.
function assignedMembers(call: CallExpression, paths: Set<string>, checker: CheckerAdapter): void {
  const [target, ...sources] = call.arguments;
  const owner = memberPath(target);
  if (!owner) return;
  for (const source of sources) {
    const value = ts.skipOuterExpressions(source);
    if (!ts.isObjectLiteralExpression(value)) {
      paths.add(owner);
      break;
    }
    for (const property of value.properties) {
      const key = staticPropertyName(property.name, checker);
      paths.add(key === undefined ? owner : `${owner}.${key}`);
    }
  }
}

// Index direct statements once. An unconditional check applies to later reads in this block
// and its branches, but never to siblings, the enclosing block, or a nested function.
function createValidatedRootLookup(checker: CheckerAdapter, exitsEarly: (statement: Statement) => boolean) {
  const byBlock = new Map<Node, Map<string, ValidationHistory>>();
  function validations(block: Block | SourceFile): Map<string, ValidationHistory> {
    const cached = byBlock.get(block);
    if (cached) return cached;
    const errors = new Map<string, Expression>();
    const checked = new Map<string, ValidationHistory>();
    const record = (input: Expression | undefined, end: number) => {
      if (!input) return;
      const key = memberPath(input);
      if (!key) return;
      const history = checked.get(key) ?? { checks: [], next: 0 };
      history.checks.push({ input, end });
      checked.set(key, history);
    };
    const recordDeclaration = (declaration: VariableDeclaration) => {
      if (declaration.initializer)
        record(validatorInput(declaration.initializer, throwingMethods, checker), declaration.end);
      rememberValidationError(declaration, errors, checker);
    };
    for (const statement of block.statements) {
      if (ts.isExpressionStatement(statement))
        record(validatorInput(statement.expression, throwingMethods, checker), statement.end);
      if (ts.isVariableStatement(statement)) statement.declarationList.declarations.forEach(recordDeclaration);
      if (ts.isIfStatement(statement) && ts.isIdentifier(statement.expression) && exitsEarly(statement.thenStatement))
        record(errors.get(statement.expression.text), statement.end);
    }
    byBlock.set(block, checked);
    return checked;
  }
  // The caller visits nodes in source order. A write to req, req.body, or ctx.request
  // invalidates checks on the replaced value, even inside a branch.
  const writes = new Map<Node, Map<string, Expression[]>>();
  function recordWrite(node: Node): void {
    const target = writtenTarget(node, checker);
    if (!target) return;
    const paths = new Set<string>();
    if (ts.isCallExpression(node)) {
      assignedMembers(node, paths, checker);
      if (!paths.size) return;
    } else assignmentTargetNames(target, paths, paths);
    if (!paths.size) {
      const path = computedWritePath(target, checker);
      if (!path) return;
      paths.add(path);
    }
    let scope: Node = ts.findAncestor(node, ts.isFunctionLike) ?? node.getSourceFile();
    while (true) {
      recordInScope(scope, target, paths);
      if (!immediateInvocation(scope) || (ts.isFunctionExpression(scope) && scope.asteriskToken)) break;
      if (isAsync(scope) && !isAwaitedAsyncInvocation(scope, checker)) break;
      scope = ts.findAncestor(scope.parent, ts.isFunctionLike) ?? node.getSourceFile();
    }
  }

  function recordInScope(scope: Node, target: Expression, paths: Set<string>): void {
    const alias = stableAlias(scope, target);
    const targets = writes.get(scope) ?? new Map<string, Expression[]>();
    const add = (path: string) => {
      const assignments = targets.get(path) ?? [];
      assignments.push(target);
      targets.set(path, assignments);
    };
    for (const path of paths) {
      add(path);
      if (alias && (path === alias.name || path.startsWith(alias.name + '.')))
        add(alias.original + path.slice(alias.name.length));
    }
    writes.set(scope, targets);
  }

  // A const alias still refers to the old object if its source has since been replaced.
  function stableAlias(scope: Node, target: Expression) {
    const owner = ownerIdentifier(target);
    if (!owner) return;
    const input = constInitializer(owner, checker);
    if (!input || input.getSourceFile() !== target.getSourceFile()) return;
    const original = memberPath(input);
    if (!original) return;
    const binding = ownerBinding(input);
    if (!binding || checker.resolveName(binding.name, target, ts.SymbolFlags.Value, false) !== binding) return;
    if (replacedSince(scope, original, binding, input.pos, target)) return;
    return { name: owner.text, original };
  }

  function ownerIdentifier(value: Expression) {
    let owner = ts.skipOuterExpressions(value);
    while (isAccess(owner)) owner = ts.skipOuterExpressions(owner.expression);
    return ts.isIdentifier(owner) ? owner : undefined;
  }

  function ownerBinding(value: Expression) {
    const owner = ownerIdentifier(value);
    return owner && checker.getSymbolAtLocation(owner);
  }

  function replacedSince(
    scope: Node,
    key: string,
    binding: SymbolAdapter,
    position: number,
    read: Expression,
  ): boolean {
    const targets = writes.get(scope);
    if (!targets) return false;
    let path = key;
    while (path) {
      const assignments = targets.get(path) ?? [];
      // Writes are in source order. Older writes cannot undo a later validation.
      for (let index = assignments.length - 1; index >= 0; index--) {
        const target = assignments[index];
        if (target.pos < position) break;
        // An assignment stores its result only after evaluating the right-hand side.
        if (
          ts.isBinaryExpression(target.parent) &&
          target.parent.left === target &&
          target.parent.right.pos <= read.pos &&
          read.end <= target.parent.right.end
        )
          continue;
        if (checker.resolveName(binding.name, target, ts.SymbolFlags.Value, false) === binding) return true;
      }
      const separator = path.lastIndexOf('.');
      if (separator < 0) break;
      path = path.slice(0, separator);
    }
    return false;
  }

  function isValidatedInScope(root: Expression, read: AccessExpression, scope: Node): boolean {
    const key = memberPath(root);
    if (!key) return false;
    for (let parent = read.parent; parent && !ts.isFunctionLike(parent); parent = parent.parent) {
      if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) continue;
      const input = latestInput(validations(parent).get(key), read.pos);
      if (!input) continue;
      const binding = ownerBinding(root);
      if (!binding || binding !== ownerBinding(input)) return false;
      // Reading req.body.user.email also requires req.body.user itself to have survived validation.
      const receiver = memberPath(read.expression);
      return receiver !== undefined && !replacedSince(scope, receiver, binding, input.pos, read);
    }
    return false;
  }

  return { recordWrite, isValidatedInScope };
}

export { createValidatedRootLookup, normalized };
