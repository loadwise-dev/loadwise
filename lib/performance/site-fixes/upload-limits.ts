import { ts, addProperty, calleeCall, nameTaken, replaceNode } from './helpers.js';
import { effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { Expression, SourceFile } from 'typescript';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

const LIMIT_NAME = 'MAX_UPLOAD_FILE_SIZE_BYTES';
const DEFAULT_LIMIT_EXPRESSION = '10 * 1024 * 1024';
const SIZE_LIMIT = `fileSize: ${LIMIT_NAME}`;

function limitDeclarationFor(uploadMaxBytes: unknown): string {
  const value =
    typeof uploadMaxBytes === 'number' && Number.isInteger(uploadMaxBytes) && uploadMaxBytes >= 1
      ? String(uploadMaxBytes)
      : DEFAULT_LIMIT_EXPRESSION;
  return `const ${LIMIT_NAME} = ${value};`;
}

// A finding proves the value is unset. Avoid erasing an operand that void still evaluates.
function canReplaceUnset(initializer: Expression): boolean {
  const value = unwrapExpression(initializer);
  return !ts.isVoidExpression(value) || ts.isNumericLiteral(unwrapExpression(value.expression));
}

function uploadLimitEdit({ finding, node, text }: SiteFixInput): TextEdit | undefined {
  if (!node || text === undefined) return;
  const call = calleeCall(node);
  if (!call) return;
  const index = finding.uploadOptionsIndex;
  if (typeof index !== 'number') return;
  const limits = `limits: { ${SIZE_LIMIT} }`;
  const options = call.arguments[index];
  if (!options) {
    if (call.arguments.length !== index) return;
    if (!index) return { start: call.arguments.pos, end: call.arguments.pos, text: `{ ${limits} }` };
    const last = call.arguments[index - 1];
    return { start: last.end, end: last.end, text: `, { ${limits} }` };
  }
  const literal = unwrapExpression(options);
  if (!ts.isObjectLiteralExpression(literal)) return;
  const existing = effectiveProperty(literal, 'limits');
  if (!existing) return addProperty(literal, limits, text);
  if (existing === 'unknown' || !ts.isPropertyAssignment(existing)) return;
  const limitsLiteral = unwrapExpression(existing.initializer);
  if (!ts.isObjectLiteralExpression(limitsLiteral)) {
    if (canReplaceUnset(existing.initializer)) return replaceNode(existing.initializer, `{ ${SIZE_LIMIT} }`);
    return;
  }
  const fileSize = effectiveProperty(limitsLiteral, 'fileSize');
  if (!fileSize) return addProperty(limitsLiteral, SIZE_LIMIT, text);
  if (fileSize === 'unknown' || !ts.isPropertyAssignment(fileSize) || !canReplaceUnset(fileSize.initializer)) return;
  return replaceNode(fileSize.initializer, LIMIT_NAME);
}

// Keep the shebang and directive prologue, then place the constant before executable code.
function limitDeclarationEdit(sourceFile: SourceFile, text: string, limitDeclaration: string): TextEdit | undefined {
  const newline = text.includes('\r\n') ? '\r\n' : '\n';
  const header = sourceFile.statements.findIndex(
    (statement) => !ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression),
  );
  let index = header === -1 ? sourceFile.statements.length : header;
  for (let statement = sourceFile.statements[index]; statement; statement = sourceFile.statements[++index]) {
    if (!ts.isImportDeclaration(statement) && !ts.isImportEqualsDeclaration(statement)) break;
  }
  const lastHeader = sourceFile.statements[index - 1];
  if (lastHeader) {
    const position = lastHeader.end;
    return { start: position, end: position, text: newline + newline + limitDeclaration };
  }
  const position = /^(?:\uFEFF)?(?:#![^\r\n]*(?:\r\n|\n|\r))?/.exec(text)?.[0].length ?? 0;
  // Leading comments can carry compiler directives or attach to the first declaration.
  const firstStatement = sourceFile.statements[0];
  if (!firstStatement || text.slice(position, firstStatement.getStart(sourceFile)).trim()) return;
  return { start: position, end: position, text: limitDeclaration + newline + newline };
}

function uploadLimitFix(site: SiteFixInput): FixResult | undefined {
  const { finding, sourceFile, text } = site;
  if (!sourceFile || text === undefined) return;
  if (nameTaken(sourceFile, LIMIT_NAME)) return;
  const edit = uploadLimitEdit(site);
  const declaration = limitDeclarationEdit(sourceFile, text, limitDeclarationFor(finding.uploadMaxBytes));
  if (!edit || !declaration) return;
  return {
    edits: [edit, declaration],
    requiresReview: true,
    requiresExplicitSelection: true,
    // Every upload site in a file adds the same declaration, so it has to stay a separate,
    // shareable hunk.
    separateEdits: true,
    note: `${LIMIT_NAME} is a starting value, not a recommendation. Choose the limit against a real upload (a workbook with embedded images can be larger) and check the gateway request limit. Preserve any inherited Multer limits when setting route options.`,
  };
}

export default { 'upload-without-size-limit': uploadLimitFix };
