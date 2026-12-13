import fs from 'node:fs';
import path from 'node:path';
import type { SkippedFile } from '../types.js';
import { isSkippedFileRecorded, recordSkippedFile } from './coverage-notes.js';

// A shebang, then comments only: where the `@flow` pragma sits.
const leadingComments = /^(?:#![^\n]*)?(?:\s|\/\/[^\n]*|\/\*[\s\S]*?\*\/)*/;
const javaScript = /\.[cm]?jsx?$/i;
// The compiler's "... can only be used in TypeScript files" diagnostics.
const typeScriptOnlyCodes = new Set([
  8002, 8003, 8004, 8005, 8006, 8008, 8009, 8010, 8011, 8012, 8013, 8016, 8017, 8037,
]);
// The rest of a line holding one statement: no second `;`, at most simple parentheses, then a comment.
const statementEnd = String.raw`(?:[^;()]|\([^()]*\))*;?\s*(?:\/\/.*)?$`;
// Whole lines only Flow accepts. Matching a marker such as `{|` anywhere would also match the inside
// of a string or a regular expression, so anything less clear keeps its own diagnostic.
const flowOnlyLines = [
  String.raw`(?:declare\s+)?(?:export\s+)?opaque\s+type\s`,
  String.raw`declare\s+export\s`,
  String.raw`import\s+typeof\s`,
  // An exact object type written on one line.
  String.raw`(?:export\s+)?type\s+[\w$]+\s*=\s*\{\|[^|{}]*\|\}`,
].map((start) => new RegExp(String.raw`^\s*${start}${statementEnd}`));

/** What classification needs from a compiler diagnostic; `line` is zero-based. */
interface SyntaxFailure {
  code?: number;
  line?: number;
}

interface UnparsedNote {
  skipped: SkippedFile;
  note: string;
}

interface FlowSkips {
  count: number;
  flowconfigByFolder: Map<string, boolean>;
}

const flowSkips = new WeakMap<SkippedFile[], FlowSkips>();

function readSource(filename: string): string {
  try {
    return fs.readFileSync(filename, 'utf8');
  } catch {
    return '';
  }
}

// A `.flowconfig` in the folder or an ancestor, searching no higher than the repository root.
function underFlowconfig(folder: string, flowconfigByFolder: Map<string, boolean>): boolean {
  const known = flowconfigByFolder.get(folder);
  if (known !== undefined) return known;
  const parent = path.dirname(folder);
  const found =
    fs.existsSync(path.join(folder, '.flowconfig')) ||
    (!fs.existsSync(path.join(folder, '.git')) && parent !== folder && underFlowconfig(parent, flowconfigByFolder));
  flowconfigByFolder.set(folder, found);
  return found;
}

// The index of the first diagnostic that Flow syntax does not clearly explain, or -1 when it explains
// them all. A pragma or `.flowconfig` only says the file may hold Flow types, so every diagnostic is
// checked, and without a pragma only type syntax counts.
function firstOrdinaryFailure(
  filename: string,
  failures: readonly SyntaxFailure[],
  flowconfigByFolder: Map<string, boolean>,
): number {
  if (!javaScript.test(filename)) return 0;
  const text = readSource(filename);
  const hasPragma = /@flow\b/.test(leadingComments.exec(text)?.[0] ?? '');
  if (!hasPragma && !underFlowconfig(path.dirname(path.resolve(filename)), flowconfigByFolder)) return 0;
  const lines = hasPragma ? text.split(/\r?\n/) : [];
  return failures.findIndex(({ code, line }) => {
    if (code !== undefined && typeScriptOnlyCodes.has(code)) return false;
    const source = line === undefined ? undefined : lines[line];
    return source === undefined || !flowOnlyLines.some((pattern) => pattern.test(source));
  });
}

// A file that does not parse is listed like any skipped file, but the Flow-typed ones share the one
// note of noteFlowSkips instead of a note each. `describe` words the diagnostic at an index.
function recordUnparsedFile(
  skippedFiles: SkippedFile[],
  filename: string,
  failures: readonly SyntaxFailure[],
  describe: (index: number) => UnparsedNote,
): void {
  let state = flowSkips.get(skippedFiles);
  if (!state) {
    state = { count: 0, flowconfigByFolder: new Map() };
    flowSkips.set(skippedFiles, state);
  }
  const ordinary = firstOrdinaryFailure(filename, failures, state.flowconfigByFolder);
  const { skipped, note } = describe(Math.max(ordinary, 0));
  if (ordinary !== -1) {
    recordSkippedFile(skippedFiles, skipped, note);
  } else if (!isSkippedFileRecorded(skippedFiles, skipped)) {
    skippedFiles.push({ file: skipped.file, reason: skipped.reason });
    state.count += 1;
  }
}

function noteFlowSkips(skippedFiles: SkippedFile[]): void {
  const state = flowSkips.get(skippedFiles);
  flowSkips.delete(skippedFiles);
  const count = state?.count;
  if (!count) return;
  const files = count === 1 ? '1 Flow-typed file was' : `${count} Flow-typed files were`;
  console.error(`Note: ${files} skipped: Flow syntax is not supported. The JSON report lists them in skippedFiles.`);
}

export { noteFlowSkips, recordUnparsedFile };
