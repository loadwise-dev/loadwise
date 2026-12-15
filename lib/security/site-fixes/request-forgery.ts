// Rule id -> build({ finding, node, sourceFile, text, load }) => { edits, note } | undefined; see
// lib/performance/site-fix.js.
import { ts, ancestor, calleeCall, replaceNode, requireReview } from '../../performance/site-fixes/helpers.js';
import type { Node, SourceFile, Statement } from 'typescript';
import type { FixResult, SiteFixBuilder, SiteFixInput, TextEdit } from '../../shared/types.js';

function pathImportEdit(sourceFile: SourceFile): TextEdit | false | undefined {
  let bindingCount = 0;
  let commonJs = /\.c[tj]s$/i.test(sourceFile.fileName);
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === 'path' && ts.isDeclarationName(node)) bindingCount++;
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'require')
      commonJs = true;
    if (
      ts.isPropertyAccessExpression(node) &&
      ts.isIdentifier(node.expression) &&
      (node.expression.text === 'exports' || (node.expression.text === 'module' && node.name.text === 'exports'))
    )
      commonJs = true;
    ts.forEachChild(node, visit);
  })(sourceFile);
  if (commonJs) return false;
  const existing = sourceFile.statements.some((statement) => {
    if (
      !ts.isImportDeclaration(statement) ||
      !statement.importClause ||
      statement.importClause.isTypeOnly ||
      !ts.isStringLiteral(statement.moduleSpecifier) ||
      !['node:path', 'path'].includes(statement.moduleSpecifier.text)
    )
      return false;
    const clause = statement.importClause;
    return (
      clause.name?.text === 'path' ||
      (clause.namedBindings && ts.isNamespaceImport(clause.namedBindings) && clause.namedBindings.name.text === 'path')
    );
  });
  if (existing) return bindingCount === 1 ? undefined : false;
  if (bindingCount || (/\.jsx?$/i.test(sourceFile.fileName) && !ts.isExternalModule(sourceFile))) return false;
  const imports = sourceFile.statements.filter(ts.isImportDeclaration);
  if (imports.length) {
    const last = imports[imports.length - 1];
    if (!/^[ \t]*(?:\r?\n|$)/.test(sourceFile.text.slice(last.end))) return false;
    return { start: last.end, end: last.end, text: "\nimport path from 'node:path';" };
  }
  let lastDirective: Statement | undefined;
  for (const stmt of sourceFile.statements) {
    if (!ts.isExpressionStatement(stmt) || !ts.isStringLiteralLike(stmt.expression)) break;
    lastDirective = stmt;
  }
  if (lastDirective) {
    if (!/^[ \t]*(?:\r?\n|$)/.test(sourceFile.text.slice(lastDirective.end))) return false;
    return { start: lastDirective.end, end: lastDirective.end, text: "\nimport path from 'node:path';" };
  }
  const prefix = /^\uFEFF?(?:#![^\n]*\n)?/.exec(sourceFile.text);
  const start = prefix?.[0].length ?? 0;
  return { start, end: start, text: "import path from 'node:path';\n" };
}

function uploadClientFilenameFix(input: SiteFixInput): FixResult | undefined {
  const { node, sourceFile } = input;
  if (!node || !sourceFile) return;
  const access = ancestor(node, ts.isPropertyAccessExpression);
  if (
    !access ||
    ts.isOptionalChain(access) ||
    (access.name.text !== 'originalname' && access.name.text !== 'originalFilename')
  )
    return;
  const importEdit = pathImportEdit(sourceFile);
  if (importEdit === false) return;
  const basename =
    "path.win32.basename(filename).replace(/^\\.{0,2}$/, () => { throw new Error('Invalid filename'); })";
  const checked = `((filename) => typeof filename === 'string' ? ${basename} : filename)(${access.getText(sourceFile)})`;
  const edits: TextEdit[] = [replaceNode(access, checked)];
  if (importEdit) edits.push(importEdit);
  return {
    edits,
    note: 'Strips both path separator styles and rejects empty or dot names. Prefer a generated filename.',
  };
}

function openRedirectFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const call = calleeCall(node);
  if (!call || !call.arguments.length) return;
  // Static Fetch and Next.js redirects require absolute URLs.
  if (
    ts.isPropertyAccessExpression(call.expression) &&
    /(?:^|\.)(?:Next)?Response$/.test(call.expression.expression.getText(sourceFile))
  )
    return;
  const target =
    call.arguments.length >= 2 && ts.isNumericLiteral(call.arguments[0]) ? call.arguments[1] : call.arguments[0];
  if (!target || ts.isStringLiteralLike(target)) return;
  const inner = ts.skipOuterExpressions(target);
  if (!ts.isIdentifier(inner) && !ts.isPropertyAccessExpression(inner) && !ts.isElementAccessExpression(inner)) {
    return;
  }
  // Evaluate once, so even a getter cannot return a different URL after validation.
  const expr = target.getText(sourceFile);
  return {
    edits: [
      replaceNode(
        target,
        `((target) => typeof target === 'string' && target.startsWith('/') && !target.startsWith('//') && !/[\\\\\\t\\r\\n]/.test(target) ? target : '/')(${expr})`,
      ),
    ],
    note: 'Restricts the redirect to a relative path starting with `/` (not `//`), falling back to `/`.',
  };
}

function pathTraversalFix(input: SiteFixInput): FixResult | undefined {
  const { node, sourceFile } = input;
  if (!node || !sourceFile) return;
  const call = calleeCall(node);
  if (!call || !call.arguments.length) return;
  const arg = call.arguments[0];
  if (!ts.isCallExpression(arg) || !ts.isPropertyAccessExpression(arg.expression)) return;
  if (arg.expression.name.text !== 'join' && arg.expression.name.text !== 'resolve') return;
  if (arg.arguments.some(ts.isSpreadElement)) return;
  // Flattening one segment cannot protect a base chosen by the requester.
  const [base, ...segments] = arg.arguments;
  if (!base || !ts.isStringLiteralLike(base) || !base.text) return;
  const dynamicSegments = segments.filter((segment) => !ts.isStringLiteralLike(segment));
  if (dynamicSegments.length !== 1) return;
  const [segment] = dynamicSegments;
  const importEdit = pathImportEdit(sourceFile);
  if (importEdit === false) return;
  const basename = `path.basename(${segment.getText(sourceFile)})`;
  const checkedName = `${basename}.replace(/^\\.{0,2}$/, () => { throw new Error('Invalid path segment'); })`;
  const edits: TextEdit[] = [replaceNode(segment, checkedName)];
  if (importEdit) edits.push(importEdit);
  return {
    edits,
    note: 'Uses the basename and throws for empty names, `.` and `..`. Verify that rejecting those inputs is appropriate.',
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'upload-client-filename': requireReview('Confirm that invalid upload names should throw.', uploadClientFilenameFix),
  'open-redirect': requireReview(
    'Rejects external URLs in redirects; confirm cross-origin redirects are not intended.',
    openRedirectFix,
  ),
  'path-traversal': requireReview(
    'Flattens the one runtime path segment with `path.basename()`; confirm nested relative paths are not required.',
    pathTraversalFix,
  ),
};

export default builders;
