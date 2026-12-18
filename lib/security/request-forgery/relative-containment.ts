// A path joined onto a fixed root and then checked with `path.relative(root, target)` stays inside the
// root once the check rejects every relative path that climbs out of it:
//
//   pathname = path.join(webroot, pathname);
//   const relative = path.relative(webroot, pathname);
//   if (relative.startsWith('..' + path.sep) || relative == '..') return res.sendStatus(404);
//   fs.stat(path.join(pathname, 'index.html'), ...);
//
// The target may be a `var` or `let` whose last write is the join, and the sink may sit in a callback
// created after the check or read a path joined onto the target with fixed segments. A bare
// `target.startsWith(root)` is not credited here: it also admits sibling directories such as
// `/srv/www-private`.
import { ts } from '../../shared/analysis/compiler.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { isPathSeparator, methodCall, pathCall, sameValue, strip } from './shared.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const maxDerivedDepth = 3;
const parentSegment = /(?:^|[/\\])\.\.(?:[/\\]|$)/;

interface JoinedTarget {
  target: Identifier;
  root: Expression;
  // The statement or declaration that wrote the joined value: checks before it saw another value.
  write: Node;
  // `path.resolve` can leave the root for another Windows drive, so the check must also reject an
  // absolute relative path.
  resolves: boolean;
}

// Every place the binding is written in its file: assignments, compound writes, `++` and destructuring.
function writesOf(symbol: SymbolAdapter, file: Node, context: SecurityRuleContext): Identifier[] {
  const writes: Identifier[] = [];
  (function visit(node: Node): void {
    if (
      ts.isIdentifier(node) &&
      node.text === symbol.name &&
      ts.isAssignmentTarget(node) &&
      context.checker.getSymbolAtLocation(node) === symbol
    )
      writes.push(node);
    ts.forEachChild(node, visit);
  })(file);
  return writes;
}

// `path.join(root, ...)` or `path.resolve(root, ...)`, optionally inside `path.normalize(...)`.
function joinCall(node: Expression | undefined, context: SecurityRuleContext): CallExpression | undefined {
  let value = strip(node);
  if (pathCall(value, 'normalize', context) && value.arguments.length === 1) value = strip(value.arguments[0]);
  if ((pathCall(value, 'join', context) || pathCall(value, 'resolve', context)) && value.arguments.length >= 2)
    return value;
}

// The statement holding a write, and the block it sits in.
function statementOf(node: Node): Node | undefined {
  return ts.findAncestor(node, (candidate) => ts.isBlock(candidate.parent) || ts.isSourceFile(candidate.parent));
}

// The target's last write is a join onto a fixed root that precedes `use`, and every earlier write is
// a preceding statement of the same block, so no path can reach `use` without passing through the join.
function joinedTarget(identifier: Identifier, use: Node, context: SecurityRuleContext): JoinedTarget | undefined {
  const symbol = context.checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const file = declaration.getSourceFile();
  const writes: { node: Node; value: Expression | undefined }[] = writesOf(symbol, file, context).map((write) => {
    const assignment = write.parent;
    const plain =
      ts.isBinaryExpression(assignment) &&
      assignment.left === write &&
      assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken;
    return { node: write, value: plain ? assignment.right : undefined };
  });
  if (declaration.initializer) writes.push({ node: declaration, value: declaration.initializer });
  writes.sort((left, right) => left.node.pos - right.node.pos);
  const last = writes.at(-1);
  const join = last && joinCall(last.value, context);
  const lastStatement = last && statementOf(last.node);
  if (!last || !join || !lastStatement || last.node.pos > use.pos) return;
  const earlierInSameBlock = writes.slice(0, -1).every((write) => {
    const statement = statementOf(write.node);
    return statement !== undefined && statement.parent === lastStatement.parent && statement.end <= last.node.pos;
  });
  if (!earlierInSameBlock) return;
  const root = strip(join.arguments[0]);
  if (!isFixedRoot(root, last.node, context)) return;
  return { target: identifier, root, write: lastStatement, resolves: pathCall(join, 'resolve', context) };
}

// A literal, or a binding no request value reaches and nothing rewrites after the join.
function isFixedRoot(root: Expression, join: Node, context: SecurityRuleContext): boolean {
  if (ts.isStringLiteralLike(root)) return root.text !== '';
  if (!ts.isIdentifier(root) || context.taint.trace(root, 'path')) return false;
  const symbol = context.checker.getSymbolAtLocation(root);
  return !!symbol && writesOf(symbol, root.getSourceFile(), context).every((write) => write.pos < join.pos);
}

// `path.join(base, 'index.html')`: fixed segments without `..` keep the result under `base`.
function joinedOntoBase(node: Expression | undefined, context: SecurityRuleContext): Expression | undefined {
  const value = strip(node);
  if (!pathCall(value, 'join', context) || value.arguments.length < 2) return;
  const [base, ...segments] = value.arguments;
  const fixed = segments.every((segment) => {
    const text = strip(segment);
    return ts.isStringLiteralLike(text) && !parentSegment.test(text.text);
  });
  return fixed ? base : undefined;
}

// The joined target a path argument reads, followed through fixed segments appended to it. `use` is
// where the argument is read: the sink, or the declaration of a path derived from the target, which
// holds the target's value at that point and not a later join.
function containedBase(
  argument: Expression,
  use: Node,
  context: SecurityRuleContext,
  depth = 0,
): JoinedTarget | undefined {
  if (depth > maxDerivedDepth) return;
  const value = strip(argument);
  const appended = joinedOntoBase(value, context);
  if (appended) return containedBase(appended, use, context, depth + 1);
  if (!ts.isIdentifier(value)) return;
  const joined = joinedTarget(value, use, context);
  if (joined) return joined;
  // `const indexPath = path.join(target, 'index.html')`, written once.
  const symbol = context.checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration)) return;
  if (writesOf(symbol, declaration.getSourceFile(), context).length) return;
  const base = joinedOntoBase(declaration.initializer, context);
  return base && containedBase(base, declaration, context, depth + 1);
}

// `path.relative(root, target)`, inline or through a binding written once after the join. The depth
// bound also ends self-referencing initializers such as `var x = x`.
function isRelativeToRoot(
  node: Expression | undefined,
  joined: JoinedTarget,
  context: SecurityRuleContext,
  depth = 0,
): boolean {
  const value = strip(node);
  if (!value || value.pos < joined.write.end || depth > maxDerivedDepth) return false;
  if (pathCall(value, 'relative', context))
    return (
      sameValue(value.arguments[0], joined.root, context.checker) &&
      sameValue(value.arguments[1], joined.target, context.checker)
    );
  if (!ts.isIdentifier(value)) return false;
  const symbol = context.checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (writesOf(symbol, declaration.getSourceFile(), context).length) return false;
  return declaration.pos >= joined.write.end && isRelativeToRoot(declaration.initializer, joined, context, depth + 1);
}

type Evidence = (condition: Expression, truth: boolean) => boolean;

function rejectionTests(joined: JoinedTarget, context: SecurityRuleContext) {
  const relative = (node: Expression | undefined) => isRelativeToRoot(node, joined, context);
  const startsWith = (condition: Expression, matches: (prefix: Expression) => boolean) => {
    const found = methodCall(condition, 'startsWith');
    return !!found && relative(found.receiver) && matches(strip(found.call.arguments[0]));
  };
  const isParent = (node: Expression) => ts.isStringLiteralLike(node) && node.text === '..';
  // `relative.startsWith('..')` also rejects names such as `..cache`, which is safe.
  const parentPrefix: Evidence = (condition, truth) => !truth && startsWith(condition, isParent);
  const parentDirectory: Evidence = (condition, truth) =>
    !truth &&
    startsWith(
      condition,
      (prefix) =>
        ts.isBinaryExpression(prefix) &&
        prefix.operatorToken.kind === ts.SyntaxKind.PlusToken &&
        isParent(strip(prefix.left)) &&
        isPathSeparator(prefix.right, context.checker),
    );
  const parentValue: Evidence = (condition, truth) => {
    if (!ts.isBinaryExpression(condition)) return false;
    const kind = condition.operatorToken.kind;
    const equal = kind === ts.SyntaxKind.EqualsEqualsEqualsToken || kind === ts.SyntaxKind.EqualsEqualsToken;
    const unequal =
      kind === ts.SyntaxKind.ExclamationEqualsEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsToken;
    if (!(equal && !truth) && !(unequal && truth)) return false;
    const left = strip(condition.left);
    const right = strip(condition.right);
    return (isParent(left) && relative(right)) || (isParent(right) && relative(left));
  };
  const absolute: Evidence = (condition, truth) =>
    !truth && pathCall(condition, 'isAbsolute', context) && relative(condition.arguments[0]);
  return { parentPrefix, parentDirectory, parentValue, absolute };
}

// A guard that runs before the sink: in the sink's own function, or around the callback that holds
// it, up to the function that wrote the joined target. The callback is created only after the guard
// passed, and the target is not written again after the join.
function isGuardedThroughCallbacks(sink: Node, joined: JoinedTarget, evidence: Evidence): boolean {
  const owner = ts.findAncestor(joined.write, ts.isFunctionLike);
  let use: Node = sink;
  for (;;) {
    if (isGuardedByCondition(use, evidence)) return true;
    const fn = ts.findAncestor(use, ts.isFunctionLike);
    if (!fn || fn === owner || !fn.parent) return false;
    use = fn.parent;
  }
}

function isRelativelyContained(sink: Node, argument: Expression, context: SecurityRuleContext): boolean {
  const joined = containedBase(argument, sink, context);
  if (!joined) return false;
  const { parentPrefix, parentDirectory, parentValue, absolute } = rejectionTests(joined, context);
  const guarded = (evidence: Evidence) => isGuardedThroughCallbacks(sink, joined, evidence);
  const climbsOut = guarded(parentPrefix) || (guarded(parentDirectory) && guarded(parentValue));
  return climbsOut && (!joined.resolves || guarded(absolute));
}

export { isRelativelyContained };
