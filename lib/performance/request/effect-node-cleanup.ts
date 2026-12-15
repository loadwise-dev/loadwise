import { ts } from '../../shared/analysis/compiler.js';
import { propertyName } from '../schema/ts-helpers.js';
import { containsMatchingNode, valueSymbol } from './phase5-ast.js';
import type {
  BinaryExpression,
  Block,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

interface DestroyLoopContext {
  containerExpr: Expression;
  nameExpr: Expression;
  hook: Node;
  checker: CheckerAdapter;
}

function isEffectHook(hook: Node): boolean {
  if (!hook.parent || !ts.isCallExpression(hook.parent)) return false;
  const callee = ts.skipOuterExpressions(hook.parent.expression);
  return ts.isIdentifier(callee) && (callee.text === 'useEffect' || callee.text === 'useLayoutEffect');
}

// Text equality only proves identity for property chains; a call such as `getLayer()` may return another object.
function isPropertyChain(expression: Expression): boolean {
  if (expression.kind === ts.SyntaxKind.ThisKeyword || ts.isIdentifier(expression)) return true;
  return ts.isPropertyAccessExpression(expression) && isPropertyChain(ts.skipOuterExpressions(expression.expression));
}

// The cleanup selector must see the creation-time name, so the name has to be a literal or a const binding.
function isStableName(nameExpr: Expression, checker: CheckerAdapter): boolean {
  const name = ts.skipOuterExpressions(nameExpr);
  if (ts.isStringLiteralLike(name)) return true;
  if (!ts.isIdentifier(name)) return false;
  const declaration = valueSymbol(name, checker)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    (declaration.parent.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const
  );
}

function sameReceiver(a: Expression, b: Expression, checker: CheckerAdapter): boolean {
  const left = ts.skipOuterExpressions(a);
  const right = ts.skipOuterExpressions(b);
  if (ts.isIdentifier(left) && ts.isIdentifier(right)) {
    const ls = valueSymbol(left, checker);
    const rs = valueSymbol(right, checker);
    return ls !== undefined && ls === rs;
  }
  return isPropertyChain(left) && left.getText() === right.getText();
}

function selectorMatchesName(selector: Expression, nameExpr: Expression, checker: CheckerAdapter): boolean {
  const sel = ts.skipOuterExpressions(selector);
  const expected = ts.skipOuterExpressions(nameExpr);
  if (ts.isStringLiteralLike(sel) && ts.isStringLiteralLike(expected)) {
    return sel.text === `.${expected.text}`;
  }
  if (ts.isTemplateExpression(sel) && sel.head.text === '.' && sel.templateSpans.length === 1) {
    const span = sel.templateSpans[0];
    if (span.literal.text !== '') return false;
    return sameReceiver(span.expression, expected, checker);
  }
  return false;
}

function topLevelStatement(node: Node, body: Block): Node | undefined {
  return ts.findAncestor(node, (ancestor) => ancestor.parent === body);
}

// The cleanup must be returned unconditionally: every other return in the effect has to exit before the node exists.
function findCleanupCallback(hook: Node, nodeDeclaration: Node): Node | undefined {
  if (!ts.isFunctionLike(hook) || !('body' in hook) || !hook.body || !ts.isBlock(hook.body)) return undefined;
  const body = hook.body;
  let found: Node | undefined;
  let unsafeReturn = false;
  const visit = (node: Node): void => {
    if (unsafeReturn) return;
    if (ts.isReturnStatement(node) && ts.findAncestor(node, ts.isFunctionLike) === hook) {
      const expr = node.expression && ts.skipOuterExpressions(node.expression);
      if (node.parent === body && expr && (ts.isArrowFunction(expr) || ts.isFunctionExpression(expr))) {
        found ??= expr;
      } else if ((topLevelStatement(node, body)?.end ?? Infinity) > nodeDeclaration.pos) {
        unsafeReturn = true;
        return;
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(hook);
  return unsafeReturn ? undefined : found;
}

function resolvesLocalHelper(callee: Expression, hook: Node, checker: CheckerAdapter): Node | undefined {
  const id = ts.skipOuterExpressions(callee);
  if (!ts.isIdentifier(id)) return undefined;
  const decl = valueSymbol(id, checker)?.valueDeclaration;
  if (
    !decl ||
    decl.getSourceFile() !== hook.getSourceFile() ||
    decl.pos < hook.pos ||
    decl.end > hook.end ||
    !ts.isVariableDeclaration(decl) ||
    !decl.initializer ||
    (decl.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const
  ) {
    return undefined;
  }
  const init = ts.skipOuterExpressions(decl.initializer);
  return ts.isArrowFunction(init) || ts.isFunctionExpression(init) ? init : undefined;
}

// A throw inside the `try` block of a try/catch within the loop body is handled there, so it cannot
// skip the destroy.
function isCaughtWithin(throwStatement: Node, loopBody: Node): boolean {
  for (let child = throwStatement; child !== loopBody && child.parent; child = child.parent) {
    const parent = child.parent;
    if (ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) return true;
  }
  return false;
}

function hasDestroyLoop(scope: Node, ctx: DestroyLoopContext, allowHelperHop: boolean): boolean {
  const { containerExpr, nameExpr, hook, checker } = ctx;
  return containsMatchingNode(scope, (node) => {
    if (allowHelperHop && ts.isCallExpression(node) && node.arguments.length === 0) {
      const helper = resolvesLocalHelper(node.expression, hook, checker);
      if (helper && hasDestroyLoop(helper, ctx, false)) return true;
    }
    if (!ts.isForOfStatement(node)) return false;
    const iterable = ts.skipOuterExpressions(node.expression);
    if (!ts.isCallExpression(iterable) || iterable.arguments.length !== 1) return false;
    const findCallee = ts.skipOuterExpressions(iterable.expression);
    if (!ts.isPropertyAccessExpression(findCallee) || findCallee.name.text !== 'find') return false;
    if (!sameReceiver(findCallee.expression, containerExpr, checker)) return false;
    if (!selectorMatchesName(iterable.arguments[0], nameExpr, checker)) return false;
    if (!ts.isVariableDeclarationList(node.initializer) || node.initializer.declarations.length !== 1) return false;
    const loopVar = node.initializer.declarations[0].name;
    if (!ts.isIdentifier(loopVar)) return false;
    const loopVarSymbol = valueSymbol(loopVar, checker);
    if (!loopVarSymbol) return false;
    // Every iteration must reach the destroy: it has to be a direct statement of a body that cannot skip ahead.
    if (
      containsMatchingNode(
        node.statement,
        (inner) =>
          ts.isContinueStatement(inner) ||
          ts.isBreakStatement(inner) ||
          ts.isReturnStatement(inner) ||
          (ts.isThrowStatement(inner) && !isCaughtWithin(inner, node.statement)),
      )
    )
      return false;
    const bodyStatements = ts.isBlock(node.statement) ? node.statement.statements : [node.statement];
    return bodyStatements.some((statement) => {
      if (!ts.isExpressionStatement(statement)) return false;
      const destroyCall = ts.skipOuterExpressions(statement.expression);
      if (!ts.isCallExpression(destroyCall) || destroyCall.arguments.length !== 0) return false;
      const destroyCallee = ts.skipOuterExpressions(destroyCall.expression);
      return (
        ts.isPropertyAccessExpression(destroyCallee) &&
        destroyCallee.name.text === 'destroy' &&
        ts.isIdentifier(destroyCallee.expression) &&
        valueSymbol(destroyCallee.expression, checker) === loopVarSymbol
      );
    });
  });
}

/** Recognizes effect-owned `new Node({ name })` instances added to a container and destroyed on cleanup. */
export function hasEffectDestroyedFreshNodeCleanup(
  hook: Node,
  callee: PropertyAccessExpression,
  loop: Node | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!isEffectHook(hook)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const receiverSymbol = valueSymbol(receiver, checker);
  const decl = receiverSymbol?.valueDeclaration;
  if (
    !decl ||
    decl.getSourceFile() !== hook.getSourceFile() ||
    decl.pos < hook.pos ||
    decl.end > hook.end ||
    !ts.isVariableDeclaration(decl) ||
    !decl.initializer ||
    (decl.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const
  ) {
    return false;
  }
  if (
    loop &&
    loop.getSourceFile() === hook.getSourceFile() &&
    loop.pos >= hook.pos &&
    loop.end <= hook.end &&
    (decl.pos < loop.pos || decl.end > loop.end)
  ) {
    return false;
  }
  const init = ts.skipOuterExpressions(decl.initializer);
  if (!ts.isNewExpression(init) || !init.arguments?.length) return false;
  const firstArg = ts.skipOuterExpressions(init.arguments[0]);
  if (!ts.isObjectLiteralExpression(firstArg)) return false;
  const nameProp = firstArg.properties.find((prop) => propertyName(prop) === 'name');
  if (!nameProp) return false;
  const nameExpr = ts.isPropertyAssignment(nameProp)
    ? nameProp.initializer
    : ts.isShorthandPropertyAssignment(nameProp)
      ? nameProp.name
      : undefined;
  if (!nameExpr || !isStableName(nameExpr, checker)) return false;
  const enclosingBlock = decl.parent.parent?.parent;
  if (!enclosingBlock || !ts.isBlock(enclosingBlock)) return false;
  let containerExpr: Expression | undefined;
  containsMatchingNode(enclosingBlock, (node) => {
    if (!ts.isCallExpression(node) || node.arguments.length !== 1) return false;
    const addCallee = ts.skipOuterExpressions(node.expression);
    if (!ts.isPropertyAccessExpression(addCallee) || addCallee.name.text !== 'add') return false;
    const arg = ts.skipOuterExpressions(node.arguments[0]);
    if (!ts.isIdentifier(arg) || valueSymbol(arg, checker) !== receiverSymbol) return false;
    containerExpr = addCallee.expression;
    return true;
  });
  if (!containerExpr) return false;
  const cleanupFn = findCleanupCallback(hook, decl);
  if (!cleanupFn) return false;
  return hasDestroyLoop(cleanupFn, { containerExpr, nameExpr, hook, checker }, true);
}

function isMemberAccess(expression: Expression): expression is PropertyAccessExpression | ElementAccessExpression {
  return ts.isPropertyAccessExpression(expression) || ts.isElementAccessExpression(expression);
}

function staticMemberName(expression: Expression): string | undefined {
  if (ts.isPropertyAccessExpression(expression)) return expression.name.text;
  if (ts.isElementAccessExpression(expression) && ts.isStringLiteralLike(expression.argumentExpression)) {
    return expression.argumentExpression.text;
  }
  return undefined;
}

// `ref['value']` and `ref.value` name the same target; a same-named binding in a nested scope does not.
function sameRefTarget(write: Expression, target: Expression, checker: CheckerAdapter): boolean {
  const left = ts.skipOuterExpressions(write);
  const right = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(left) && ts.isIdentifier(right)) {
    const leftSymbol = valueSymbol(left, checker);
    const rightSymbol = valueSymbol(right, checker);
    // An unresolved binding cannot be told apart, so it counts as the same target and keeps the
    // finding.
    return leftSymbol && rightSymbol ? leftSymbol === rightSymbol : left.text === right.text;
  }
  if (left.kind === ts.SyntaxKind.ThisKeyword || right.kind === ts.SyntaxKind.ThisKeyword)
    return left.kind === right.kind;
  if (!isMemberAccess(left) || !isMemberAccess(right)) return false;
  const leftName = staticMemberName(left);
  return (
    leftName !== undefined &&
    leftName === staticMemberName(right) &&
    sameRefTarget(left.expression, right.expression, checker)
  );
}

function isAliasAssignment(node: Node, target: Expression, checker: CheckerAdapter): node is BinaryExpression {
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    sameRefTarget(node.left, target, checker)
  );
}

function isAssignment(node: Node): node is BinaryExpression {
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// The expressions an assignment writes: the left side, or each target of a destructuring pattern.
// Defaults and computed keys only read, so `({ [ref.value]: x } = obj)` does not write the ref.
function assignmentTargets(left: Expression): Expression[] {
  const target = ts.skipOuterExpressions(left);
  if (ts.isBinaryExpression(target) && target.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    return assignmentTargets(target.left);
  }
  if (ts.isArrayLiteralExpression(target)) {
    return target.elements.flatMap((element) =>
      ts.isOmittedExpression(element)
        ? []
        : assignmentTargets(ts.isSpreadElement(element) ? element.expression : element),
    );
  }
  if (ts.isObjectLiteralExpression(target)) {
    return target.properties.flatMap((property) => {
      if (ts.isPropertyAssignment(property)) return assignmentTargets(property.initializer);
      if (ts.isShorthandPropertyAssignment(property)) return [property.name];
      if (ts.isSpreadAssignment(property)) return assignmentTargets(property.expression);
      return [];
    });
  }
  return [target];
}

function isRefWrite(node: Node, target: Expression, checker: CheckerAdapter): node is BinaryExpression {
  return isAssignment(node) && assignmentTargets(node.left).some((write) => sameRefTarget(write, target, checker));
}

function refRoot(target: Expression): Identifier | undefined {
  let current = ts.skipOuterExpressions(target);
  while (isMemberAccess(current)) current = ts.skipOuterExpressions(current.expression);
  return ts.isIdentifier(current) ? current : undefined;
}

type BindingSymbol = NonNullable<ReturnType<typeof valueSymbol>>;

// The binding that `const refAlias = ref` or `refAlias = ref` copies the ref root into.
function refCopyBinding(node: Node, rootSymbol: BindingSymbol, checker: CheckerAdapter): BindingSymbol | undefined {
  const copy =
    ts.isVariableDeclaration(node) && node.initializer
      ? { name: node.name, value: node.initializer }
      : ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken
        ? { name: ts.skipOuterExpressions(node.left), value: node.right }
        : undefined;
  if (!copy || !ts.isIdentifier(copy.name)) return undefined;
  const copied = ts.skipOuterExpressions(copy.value);
  if (!ts.isIdentifier(copied) || valueSymbol(copied, checker) !== rootSymbol) return undefined;
  return valueSymbol(copy.name, checker);
}

// A copy of the ref only matters when it is written through, as in `refAlias.value &&= other` or a
// destructuring target rooted at it. Reassigning the copy itself leaves the original ref unchanged.
function writesThroughCopy(node: Node, copies: Set<BindingSymbol>, checker: CheckerAdapter): boolean {
  if (!isAssignment(node)) return false;
  return assignmentTargets(node.left).some((write) => {
    if (!isMemberAccess(write)) return false;
    const root = refRoot(write);
    const symbol = root && valueSymbol(root, checker);
    return symbol !== undefined && copies.has(symbol);
  });
}

// The alias only covers the registration when an earlier statement in the same block always stores it.
function storesAliasBefore(registration: CallExpression, target: Expression, checker: CheckerAdapter): boolean {
  const statement = registration.parent;
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const statements = statement.parent.statements;
  return statements
    .slice(0, statements.indexOf(statement))
    .some(
      (candidate) => ts.isExpressionStatement(candidate) && isAliasAssignment(candidate.expression, target, checker),
    );
}

/** Recognizes `ref.value = el` stored before registration inside a lifecycle hook when every assignment in the enclosing composable targets the same emitter. */
export function isStoredReceiverAlias(
  cleanupReceiver: Expression,
  regReceiver: Expression,
  registration: CallExpression,
  hook: Node,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isIdentifier(regReceiver)) return false;
  const regSymbol = valueSymbol(regReceiver, checker);
  const regDecl = regSymbol?.valueDeclaration;
  if (
    !regDecl ||
    regDecl.getSourceFile() !== hook.getSourceFile() ||
    regDecl.pos < hook.pos ||
    regDecl.end > hook.end ||
    !ts.isVariableDeclaration(regDecl) ||
    (regDecl.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const
  ) {
    return false;
  }
  if (!storesAliasBefore(registration, cleanupReceiver, checker)) return false;
  const scope = ts.findAncestor(hook.parent, ts.isFunctionLike) ?? hook;
  const root = refRoot(cleanupReceiver);
  const rootSymbol = root && valueSymbol(root, checker);
  const copies = new Set<BindingSymbol>();
  const collectCopies = (node: Node): void => {
    const copy = rootSymbol && refCopyBinding(node, rootSymbol, checker);
    if (copy) copies.add(copy);
    ts.forEachChild(node, collectCopies);
  };
  collectCopies(scope);
  let allMatch = true;
  const visit = (node: Node): void => {
    if (!allMatch) return;
    // The assignment that makes the copy is not a write through it.
    if (
      rootSymbol &&
      copies.size &&
      !refCopyBinding(node, rootSymbol, checker) &&
      writesThroughCopy(node, copies, checker)
    ) {
      allMatch = false;
      return;
    }
    if (isRefWrite(node, cleanupReceiver, checker)) {
      const rhs = ts.skipOuterExpressions(node.right);
      // Compound writes such as `&&=` can swap the element, so only a plain `=` of the same emitter matches.
      if (
        node.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
        !ts.isIdentifier(rhs) ||
        valueSymbol(rhs, checker) !== regSymbol
      ) {
        allMatch = false;
        return;
      }
    }
    ts.forEachChild(node, visit);
  };
  // Assignments elsewhere in the composable could swap the ref before the unmount cleanup reads it.
  visit(scope);
  return allMatch;
}
