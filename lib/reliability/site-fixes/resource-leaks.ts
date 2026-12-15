// Moves the release of a file handle, query runner or browser into a finally block. The statements
// after the acquisition keep their indentation so the change stays a small, reviewable hunk; the
// project's formatter re-indents them.
import { ts, ancestor, indentationAt } from '../../performance/site-fixes/helpers.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { walkNodes } from '../walk.js';
import type { CallExpression, ExpressionStatement, Node, SourceFile, Statement, VariableDeclaration } from 'typescript';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

const reviewNote =
  'The statements after the acquisition now sit in a try block, so the release also runs when one of them throws. Re-indent them with your formatter and check that nothing declared inside is used after the block.';

interface ReleaseSpec {
  // Methods that already count as releasing, such as `close` for a launched browser.
  methods: readonly string[];
  // The call written into a new finally block.
  call: string;
}

function releaseSpecFor(ruleId: string, declaration: VariableDeclaration): ReleaseSpec | undefined {
  if (ruleId === 'query-runner-not-released') return { methods: ['release'], call: 'release' };
  if (ruleId === 'file-handle-not-closed') return { methods: ['close'], call: 'close' };
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  const call =
    initializer && ts.isAwaitExpression(initializer) ? ts.skipOuterExpressions(initializer.expression) : undefined;
  const callee = call && ts.isCallExpression(call) ? ts.skipOuterExpressions(call.expression) : undefined;
  const connects = callee !== undefined && ts.isPropertyAccessExpression(callee) && callee.name.text === 'connect';
  const connectsByName = callee !== undefined && ts.isIdentifier(callee) && callee.text === 'connect';
  return connects || connectsByName
    ? { methods: ['disconnect', 'close'], call: 'disconnect' }
    : { methods: ['close'], call: 'close' };
}

function isAsyncContext(statement: Statement): boolean {
  const owner = ancestor(statement.parent, (node) => ts.isFunctionLike(node) || ts.isClassStaticBlockDeclaration(node));
  // The syntax-only builder cannot infer package type or compiler module settings.
  if (!owner) return /\.m[jt]s$/i.test(statement.getSourceFile().fileName);
  return ts.isFunctionLike(owner) && Boolean(ts.getCombinedModifierFlags(owner) & ts.ModifierFlags.Async);
}

function callsOnVariable(statements: readonly Statement[], name: string, methods: readonly string[]): CallExpression[] {
  const calls: CallExpression[] = [];
  const collect = (node: Node): void => {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ts.isIdentifier(node.expression.expression) &&
      node.expression.expression.text === name &&
      methods.includes(node.expression.name.text)
    )
      calls.push(node);
  };
  for (const statement of statements) walkNodes(statement, collect);
  return calls;
}

// `return handle.readFile();` hands back a promise that is still running when the finally block
// closes the handle, so the release would come too early.
function resourceEscapes(node: Node, name: string): boolean {
  if (!ts.isIdentifier(node) || node.text !== name) return false;
  const access = node.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== node) return true;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access) return true;
  if (ts.isAwaitExpression(call.parent)) return false;
  const declaration = call.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return true;
  const statement = declaration.parent.parent;
  if (
    !ts.isVariableStatement(statement) ||
    !ts.isBlock(statement.parent) ||
    statement.declarationList.declarations.length !== 1
  )
    return true;
  const siblings = statement.parent.statements;
  const next = siblings[siblings.indexOf(statement) + 1];
  const value = next && (ts.isReturnStatement(next) || ts.isExpressionStatement(next)) && next.expression;
  return (
    !value ||
    !ts.isAwaitExpression(value) ||
    !ts.isIdentifier(value.expression) ||
    value.expression.text !== declaration.name.text
  );
}

function unsafeToRelease(statements: readonly Statement[], resourceName: string): boolean {
  const pending = new Set<string>();
  let found = false;
  const visit = (node: Node): void => {
    if (found) return;
    if (ts.isFunctionLike(node)) {
      walkNodes(node, (child) => {
        if (ts.isIdentifier(child) && child.text === resourceName) found = true;
      });
      return;
    }
    // A stale finding can outlive a reassignment. The finally block must still own the same resource.
    if (resourceEscapes(node, resourceName)) found = true;
    if (ts.isVariableDeclarationList(node) && !hasBitFlag(node.flags, ts.NodeFlags.BlockScoped)) found = true;
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      if (containsUnawaitedCall(node.initializer, pending)) pending.add(node.name.text);
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(node.left)
    ) {
      if (containsUnawaitedCall(node.right, pending)) pending.add(node.left.text);
    }
    if (ts.isReturnStatement(node) && node.expression && containsUnawaitedCall(node.expression, pending)) found = true;
    ts.forEachChild(node, visit);
  };
  for (const statement of statements) visit(statement);
  return found;
}

function containsUnawaitedCall(expression: Node, pending: ReadonlySet<string>): boolean {
  if (ts.isAwaitExpression(expression) || ts.isFunctionLike(expression)) return false;
  if (ts.isIdentifier(expression)) return pending.has(expression.text);
  if (ts.isCallExpression(expression) || ts.isNewExpression(expression) || ts.isTaggedTemplateExpression(expression))
    return true;
  return ts.forEachChild(expression, (child) => containsUnawaitedCall(child, pending) || undefined) ?? false;
}

// The whole statement `await x.close();` when `call` is all of it.
function releaseStatementOf(call: CallExpression): ExpressionStatement | undefined {
  const parent = call.parent;
  const statement = ts.isAwaitExpression(parent) ? parent.parent : parent;
  return ts.isExpressionStatement(statement) ? statement : undefined;
}

// A strict-mode function declaration moved into try is no longer visible to earlier calls
// or closures. The acquisition itself may reference it too.
function hidesHoistedFunction(statements: readonly Statement[], boundary: number): boolean {
  const names = new Set(
    statements
      .slice(boundary)
      .flatMap((statement) => (ts.isFunctionDeclaration(statement) && statement.name ? [statement.name.text] : [])),
  );
  if (!names.size) return false;
  const referencesName = (node: Node): boolean =>
    (ts.isIdentifier(node) && names.has(node.text)) ||
    (ts.forEachChild(node, (child) => referencesName(child) || undefined) ?? false);
  return statements.slice(0, boundary).some(referencesName);
}

function wrapInFinally({ finding, node, sourceFile, text }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile || text === undefined) return;
  const declaration = ancestor(node, ts.isVariableDeclaration);
  if (!declaration || !ts.isIdentifier(declaration.name)) return;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || statement.modifiers || statement.declarationList.declarations.length !== 1)
    return;
  // Module level is left alone: wrapping would pull exports, imports and declarations into the try
  // block and relies on top-level await, which only ES modules have.
  const block = statement.parent;
  if (!ts.isBlock(block)) return;
  const boundary = block.statements.indexOf(statement) + 1;
  if (hidesHoistedFunction(block.statements, boundary)) return;
  const following = block.statements.slice(boundary);
  const last = following.at(-1);
  const spec = releaseSpecFor(finding.ruleId, declaration);
  if (!last || !spec || !isAsyncContext(statement)) return;
  if (unsafeToRelease(following, declaration.name.text)) return;
  return buildEdits({ sourceFile, text, name: declaration.name.text, statement, following, last, spec });
}

interface WrapPlan {
  sourceFile: SourceFile;
  text: string;
  name: string;
  statement: Statement;
  following: readonly Statement[];
  last: Statement;
  spec: ReleaseSpec;
}

function buildEdits({ sourceFile, text, name, statement, following, last, spec }: WrapPlan): FixResult | undefined {
  const indentation = indentationAt(text, statement.getStart(sourceFile));
  const existing = callsOnVariable(following, name, spec.methods);
  const releaseText = `await ${name}.${spec.call}();`;
  const open: TextEdit = { start: statement.end, end: statement.end, text: `\n${indentation}try {` };
  if (existing.length === 0) {
    const close: TextEdit = {
      start: last.end,
      end: last.end,
      text: `\n${indentation}} finally {\n${indentation}  ${releaseText}\n${indentation}}`,
    };
    return { edits: [open, close], note: reviewNote, requiresReview: true };
  }
  // Only a release that is a whole statement ending the block can be moved without reordering code.
  const [release] = existing;
  const releaseStatement = existing.length === 1 ? releaseStatementOf(release) : undefined;
  if (!releaseStatement || releaseStatement !== last || following.length < 2) return;
  const releaseSource = releaseStatement.getText(sourceFile);
  const close: TextEdit = {
    start: releaseStatement.getStart(sourceFile),
    end: releaseStatement.end,
    text: `} finally {\n${indentation}  ${releaseSource}\n${indentation}}`,
  };
  return { edits: [open, close], note: reviewNote, requiresReview: true };
}

export default {
  'file-handle-not-closed': wrapInFinally,
  'query-runner-not-released': wrapInFinally,
  'browser-not-closed': wrapInFinally,
};
