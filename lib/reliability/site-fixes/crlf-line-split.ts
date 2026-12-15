import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { ancestor, replaceNode, ts } from '../../performance/site-fixes/helpers.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { SiteFixBuilder, SiteFixInput } from '../../shared/types.js';

function splitAtFinding(node: Node, sourceFile: SourceFile): CallExpression | undefined {
  const start = node.getStart(sourceFile);
  let split: CallExpression | undefined;
  for (let call = ancestor(node, ts.isCallExpression); call; call = ancestor(call.parent, ts.isCallExpression)) {
    const callStart = call.getStart(sourceFile);
    if (callStart < start) break;
    if (callStart !== start || staticMemberName(call.expression) !== 'split') continue;
    if (split) return;
    split = call;
  }
  return split;
}

function isSplitResult(value: Expression, split: CallExpression, names: ReadonlySet<string>): boolean {
  const source = ts.skipOuterExpressions(value);
  if (
    ts.isCallExpression(source) &&
    ts.isPropertyAccessExpression(source.expression) &&
    ['slice', 'filter', 'map'].includes(source.expression.name.text)
  )
    return isSplitResult(source.expression.expression, split, names);
  return source === split || (ts.isIdentifier(source) && names.has(source.text));
}

// Retain possible aliases across branches, including variables assigned after declaration.
function splitResultNames(split: CallExpression, scope: Node): Set<string> {
  const names = new Set<string>();
  const record = (target: Node, value: Expression): void => {
    if (ts.isIdentifier(target) && isSplitResult(value, split, names)) names.add(target.text);
  };
  const visit = (node: Node): void => {
    if (ts.isVariableDeclaration(node) && node.initializer) record(node.name, node.initializer);
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
      record(node.left, node.right);
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return names;
}

function mentions(node: Node, split: CallExpression, names: ReadonlySet<string>): boolean {
  if (node === split || (ts.isIdentifier(node) && names.has(node.text))) return true;
  return Boolean(ts.forEachChild(node, (child) => mentions(child, split, names) || undefined));
}

// Lines split on '\n' keep their '\r' and a later join restores CRLF endings. After the edit that
// join would write LF endings instead, so the edit is not offered.
function mayRejoinSplitLines(split: CallExpression, sourceFile: SourceFile): boolean {
  // Include nested closures that could capture the lines, but not unrelated sibling functions.
  const scope = ancestor(split, ts.isFunctionLike) ?? sourceFile;
  const names = splitResultNames(split, scope);
  const holdsLines = (value: Expression) => isSplitResult(value, split, names);
  const visit = (node: Node): boolean => {
    if (
      ts.isVariableDeclaration(node) &&
      ts.isArrayBindingPattern(node.name) &&
      node.initializer &&
      holdsLines(node.initializer)
    )
      return true;
    if (ts.isBinaryExpression(node) && ts.isArrayLiteralExpression(node.left) && holdsLines(node.right)) return true;
    // The receiving function or caller can rejoin the array outside this scope.
    if ((ts.isCallExpression(node) || ts.isNewExpression(node)) && node.arguments?.some(holdsLines)) return true;
    if (ts.isReturnStatement(node) && node.expression && holdsLines(node.expression)) return true;
    if (
      ts.isCallExpression(node) &&
      (ts.isPropertyAccessExpression(node.expression) || ts.isElementAccessExpression(node.expression)) &&
      staticMemberName(node.expression) === 'join' &&
      mentions(node.expression.expression, split, names)
    )
      return true;
    return Boolean(ts.forEachChild(node, (child) => visit(child) || undefined));
  };
  return visit(scope);
}

function crlfSplitFix({ finding, node, sourceFile }: SiteFixInput) {
  if (!node || !sourceFile || finding.fixable === false) return;
  const split = splitAtFinding(node, sourceFile);
  const delimiter = split?.arguments[0];
  if (!split || !delimiter || !ts.isStringLiteralLike(delimiter) || delimiter.text !== '\n') return;
  if (mayRejoinSplitLines(split, sourceFile)) return;
  return {
    edits: [replaceNode(delimiter, '/\\r?\\n/')],
    note: 'The delimiter handles LF and CRLF line endings. Review the other consumers of the split lines.',
    requiresReview: true,
  };
}

export default { 'crlf-unsafe-line-split': crlfSplitFix } satisfies Record<string, SiteFixBuilder>;
