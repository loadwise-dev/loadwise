// The parts of fix-hunks.ts and fix-presentation-comments.ts that read the compiler's syntax tree. Only the site-fix
// builders of the TypeScript scan engine use them, and they are deleted with those builders: `loadwise fix` itself
// asks the Go engine (lib/shared/system/syntax-engine.ts).
import * as ts from 'typescript';
import type { Node, SourceFile } from 'typescript';
import type * as Typescript from 'typescript';
import { findLineIndex } from '../../performance/sql/locations.js';
import { applyEdits, overlapping } from './fix-hunks.js';
import { whyComment } from './fix-presentation.js';
import type { LoadedFile, TextEdit } from '../types.js';
import type { CommentableEdit } from '../types/fix-hunks.js';
import type {
  CommentedEdits,
  ParsedSource,
  TypeScript,
  WhyCommentInput,
  WhyCommentResult,
} from '../types/fix-presentation.js';

// The innermost node whose span starts at the reported position.
function innermostNodeAt(ts: typeof Typescript, sourceFile: SourceFile, offset: number): Node | undefined {
  let found: Node | undefined;
  (function visit(node: Node): void {
    if (node.getStart(sourceFile) <= offset && offset < node.end) {
      found = node;
      ts.forEachChild(node, visit);
    }
  })(sourceFile);
  return found;
}

function nodeAtPosition(entry: LoadedFile, offset: number): Node | undefined {
  if (!entry.sourceFile) return undefined;
  return innermostNodeAt(ts, entry.sourceFile, offset);
}

function parseErrorCount(entry: Pick<LoadedFile, 'absolute' | 'scriptKind'>, text: string): number {
  const reparsed = ts.createSourceFile(entry.absolute, text, ts.ScriptTarget.Latest, false, entry.scriptKind);
  return reparsed.parseDiagnostics?.length ?? 0;
}

function validFix(entry: LoadedFile, edits: readonly TextEdit[] | undefined): boolean {
  if (!edits?.length || overlapping(edits)) return false;
  if (edits.some((edit: TextEdit) => edit.start < 0 || edit.end > entry.text.length || edit.start > edit.end))
    return false;
  if (!entry.sourceFile) return true;
  return parseErrorCount(entry, applyEdits(entry.text, edits)) <= (entry.sourceFile.parseDiagnostics?.length ?? 0);
}

const templateOrJsx = (ts: TypeScript, node: Node): boolean =>
  ts.isTemplateExpression(node) ||
  ts.isTaggedTemplateExpression(node) ||
  ts.isJsxElement(node) ||
  ts.isJsxFragment(node) ||
  ts.isJsxSelfClosingElement(node);

// The statement, class member or interface member that holds the node. Undefined inside a template
// or JSX, and in a catch block, where any comment counts as handling the error.
function holdingStatement(ts: TypeScript, node: Node | undefined): Node | undefined {
  let statement: Node | undefined = node;
  while (statement && !ts.isSourceFile(statement)) {
    const parent = statement.parent;
    if (
      ts.isSourceFile(parent) ||
      ts.isBlock(parent) ||
      ts.isModuleBlock(parent) ||
      ts.isCaseClause(parent) ||
      ts.isDefaultClause(parent) ||
      (ts.isClassElement(statement) && ts.isClassLike(parent)) ||
      (ts.isTypeElement(statement) && ts.isInterfaceDeclaration(parent))
    )
      break;
    statement = parent;
  }
  if (!statement || ts.isSourceFile(statement)) return;
  if (ts.isBlock(statement.parent) && ts.isCatchClause(statement.parent.parent)) return;
  for (let ancestor = statement.parent; ancestor; ancestor = ancestor.parent) {
    if (templateOrJsx(ts, ancestor)) return;
  }
  return statement;
}

const containers = (ts: TypeScript, node: Node): boolean =>
  ts.isSourceFile(node) || ts.isBlock(node) || ts.isModuleBlock(node) || ts.isCaseBlock(node) || ts.isClassLike(node);

// Statements that hold the fixed site, most direct first: the finding's own statement when the fix
// edits it, then the statement at each edit nearest the finding. An edit that only deletes, or
// starts between statements, holds none.
function candidateStatements(
  ts: TypeScript,
  entry: ParsedSource,
  edits: readonly TextEdit[],
  findingOffset: number,
): Node[] {
  const { sourceFile, text } = entry;
  const candidates: Node[] = [];
  const findingStatement = holdingStatement(ts, innermostNodeAt(ts, sourceFile, findingOffset));
  const touches = (edit: TextEdit, node: Node) => edit.start <= node.end && edit.end >= node.getStart(sourceFile);
  if (findingStatement && edits.some((edit: TextEdit) => touches(edit, findingStatement)))
    candidates.push(findingStatement);
  const distance = (edit: TextEdit) => Math.max(0, edit.start - findingOffset, findingOffset - edit.end);
  for (const edit of [...edits].sort((left, right) => distance(left) - distance(right))) {
    if (!edit.text) continue;
    const codeStart =
      edit.start + (/^\s*/.exec(text.slice(edit.start, Math.max(edit.start, edit.end)))?.[0].length ?? 0);
    const node = innermostNodeAt(ts, sourceFile, codeStart);
    if (!node || containers(ts, node)) continue;
    const statement = holdingStatement(ts, node);
    if (statement && !candidates.includes(statement)) candidates.push(statement);
  }
  return candidates;
}

// Standalone comments directly above a statement (a review directive, JSDoc,
// eslint-disable-next-line) stay attached to it, so the why-comment goes above them. Returns the
// first row of that block, or `present` when it already holds this rule's comment.
function commentBlockTop(
  ts: TypeScript,
  entry: ParsedSource,
  statement: Node,
  row: number,
  comment: string,
): number | 'present' {
  const { text, lineStarts } = entry;
  const rulePrefix = comment.slice(0, comment.indexOf(':') + 1);
  let top = row;
  for (const range of [...(ts.getLeadingCommentRanges(text, statement.pos) ?? [])].reverse()) {
    const firstRow = findLineIndex(lineStarts, range.pos);
    if (findLineIndex(lineStarts, range.end - 1) !== top - 1 || /\S/.test(text.slice(lineStarts[firstRow], range.pos)))
      break;
    if (text.slice(range.pos, range.end).startsWith(rulePrefix)) return 'present';
    top = firstRow;
  }
  return top;
}

// The edits with the comment line inserted above the statement and the row it goes above, `present`
// when the comment is already there, or undefined when the statement has no line of its own or an
// edit spans the insertion point.
function commentedEdits(
  ts: TypeScript,
  entry: ParsedSource,
  edits: readonly CommentableEdit[],
  statement: Node,
  { comment, separateEdits }: { comment: string; separateEdits: boolean },
): CommentedEdits | 'present' | undefined {
  const { text, lineStarts } = entry;
  const start = statement.getStart(entry.sourceFile);
  const row = findLineIndex(lineStarts, start);
  const indentation = text.slice(row === 0 && text.startsWith('\uFEFF') ? 1 : lineStarts[row], start);
  // Code before the statement on its line, such as `} else {`, leaves no line of its own to
  // comment.
  if (/\S/.test(indentation)) return;
  const top = commentBlockTop(ts, entry, statement, row, comment);
  if (top === 'present') return top;
  const offset = top === 0 && text.startsWith('\uFEFF') ? 1 : lineStarts[top];
  const lineBreak = text.includes('\r\n') ? '\r\n' : '\n';
  const line = comment
    .split('\n')
    .map((commentLine) => indentation + commentLine + lineBreak)
    .join('');
  if (edits.some((edit: CommentableEdit) => edit.start < offset && offset < edit.end)) return;
  const atOffset = edits.filter((edit: CommentableEdit) => edit.start === offset);
  if (!atOffset.length)
    return { edits: [...edits, { start: offset, end: offset, text: line, comment: true }], row: top };
  // A shared insertion must stay identical across the fixes that make it, so it takes no comment.
  if (atOffset.length > 1 || (separateEdits && atOffset[0].end === offset)) return;
  return {
    edits: edits.map((edit: CommentableEdit) => (edit === atOffset[0] ? { ...edit, text: line + edit.text } : edit)),
    row: top,
  };
}

// Adds the rule's why-comment above the statement holding the primary fixed site. Returns the
// edits unchanged and no comment when the comment is already there or there is no safe place for
// it.
function withWhyComment({
  ruleId,
  entry,
  edits,
  findingOffset,
  separateEdits = false,
}: WhyCommentInput): WhyCommentResult {
  const comment = whyComment(ruleId);
  if (!comment || !entry?.sourceFile || !edits?.length) return { edits };
  const source: ParsedSource = { sourceFile: entry.sourceFile, text: entry.text, lineStarts: entry.lineStarts };
  for (const statement of candidateStatements(ts, source, edits, findingOffset)) {
    const commented = commentedEdits(ts, source, edits, statement, { comment, separateEdits });
    if (commented === 'present') break;
    if (commented) return { ...commented, comment };
  }
  return { edits };
}

export { innermostNodeAt, nodeAtPosition, parseErrorCount, validFix, withWhyComment };
