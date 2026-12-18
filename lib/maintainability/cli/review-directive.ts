// `// loadwise-reviewed <rule-id> -- <reason>` on the line above a finding records a human review:
// the finding becomes contextual with that reason. A finding about a whole file is reported on line
// 1, so there the comment is line 1 itself. Declared contracts cannot be dismissed this way.
import fs from 'node:fs';
import path from 'node:path';
import { noteUnreadable } from '../../shared/reporting/coverage-notes.js';
import * as ts from 'typescript';
import type { Node, ScriptKind, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';

const directive =
  /^[\t ]*\/\/[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\t \r\n])?)[\t ]*$/;
const protectedRules = new Set(['file-placement', 'folder-boundary', 'data-access-boundary', 'query-mutates-state']);
const scriptKinds: Record<string, ScriptKind> = {
  '.ts': 3,
  '.mts': 3,
  '.cts': 3,
  '.tsx': 4,
  '.js': 1,
  '.cjs': 1,
  '.mjs': 1,
  '.jsx': 2,
};

interface ReviewedSource {
  text: string;
  lines: string[];
  // The offset of each entry of `lines`.
  lineStarts: number[];
  scriptKind: ScriptKind;
  sourceFile?: SourceFile;
}

function supportsReviewDirective(finding: Finding): boolean {
  return (
    !protectedRules.has(finding.ruleId) &&
    finding.file !== undefined &&
    Object.hasOwn(scriptKinds, path.extname(finding.file).toLowerCase())
  );
}

// Template text, JSX and block comments can look like a directive; only a real line comment in a
// token's leading trivia counts.
function isLineComment(sourceFile: SourceFile, offset: number): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found || offset < node.pos || offset >= node.end) return;
    if (offset < node.getStart(sourceFile)) {
      found = Boolean(
        ts
          .getLeadingCommentRanges(sourceFile.text, node.pos)
          ?.some((range) => range.pos === offset && range.kind === ts.SyntaxKind.SingleLineCommentTrivia),
      );
      return;
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  return found;
}

function reviewedSource(text: string, scriptKind: ScriptKind): ReviewedSource {
  const lines = text.split('\n');
  const lineStarts: number[] = [];
  let offset = 0;
  for (const line of lines) {
    lineStarts.push(offset);
    offset += line.length + 1;
  }
  return { text, lines, lineStarts, scriptKind };
}

function createSourceLoader(root: string, sourceLines: Map<string, string[]>) {
  const files = new Map<string, ReviewedSource | undefined>();
  return function load(file: string): ReviewedSource | undefined {
    if (files.has(file)) return files.get(file);
    let entry: ReviewedSource | undefined;
    const scriptKind = scriptKinds[path.extname(file).toLowerCase()];
    try {
      if (scriptKind !== undefined) {
        const absolute = path.resolve(root, file);
        const text = fs.readFileSync(absolute, 'utf8').replace(/^\uFEFF/, '');
        if (text.includes('-reviewed')) entry = reviewedSource(text, scriptKind);
        // IDs trim the line, so a trailing CR and the leading BOM do not affect the hash.
        sourceLines.set(absolute, entry?.lines ?? text.split('\n'));
      }
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      // A file that is gone is expected; one that exists but cannot be read has its review
      // directives unseen.
      noteUnreadable({ error, location: file, consequence: 'its review directives were not seen' });
      entry = undefined;
    }
    files.set(file, entry);
    return entry;
  };
}

function applyReviewDirectives(findings: Finding[], root: string): Map<string, string[]> {
  const sourceLines = new Map<string, string[]>();
  const load = createSourceLoader(root, sourceLines);
  for (const finding of findings) {
    const { file, line } = finding;
    if (!supportsReviewDirective(finding) || file === undefined || line === undefined || !(line >= 1)) continue;
    const entry = load(file);
    // The comment sits above the flagged line, or is line 1 for a finding about the whole file.
    const directiveIndex = Math.max(line - 2, 0);
    const previous = entry?.lines[directiveIndex]?.replace(/\r$/, '');
    if (!entry || !previous) continue;
    const match = directive.exec(previous);
    if (!match || match[1] !== finding.ruleId) continue;
    if (!entry.sourceFile) {
      entry.sourceFile = ts.createSourceFile(file, entry.text, ts.ScriptTarget.Latest, true, entry.scriptKind);
    }
    if (isLineComment(entry.sourceFile, entry.lineStarts[directiveIndex] + previous.indexOf('//')))
      finding.contextualReason = 'Reviewed in source: ' + match[2];
  }
  return sourceLines;
}

/** One `// loadwise-reviewed` comment found in a source file. */
interface ReviewDirective {
  ruleId: string;
  reason: string;
  /** The line of the comment itself, counted from 1. It dismisses a finding on the next line, or on line 1 when it is line 1. */
  line: number;
}

// Lists the comments `applyReviewDirectives` would honour, whether or not a finding sits below them.
function listReviewDirectives(file: string, text: string): ReviewDirective[] {
  const scriptKind = scriptKinds[path.extname(file).toLowerCase()];
  const source = text.replace(/^\uFEFF/, '');
  if (scriptKind === undefined || !source.includes('-reviewed')) return [];
  const entry = reviewedSource(source, scriptKind);
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, scriptKind);
  const directives: ReviewDirective[] = [];
  entry.lines.forEach((rawLine, index) => {
    const line = rawLine.replace(/\r$/, '');
    const match = directive.exec(line);
    if (match && isLineComment(sourceFile, entry.lineStarts[index] + line.indexOf('//')))
      directives.push({ ruleId: match[1], reason: match[2], line: index + 1 });
  });
  return directives;
}

export { applyReviewDirectives, listReviewDirectives, supportsReviewDirective };
export type { ReviewDirective };
