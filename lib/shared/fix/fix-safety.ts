import * as ts from 'typescript';
import type { Node } from 'typescript';
import type { FileUpdate } from '../types/fix-run.js';
export { needsFixReview } from './review-fix-mode.js';
// Safety net for every generated fix: the new text of a JavaScript or TypeScript file must not parse worse than the
// original did. A builder bug that leaves a stray token then refuses that file instead of breaking the project.

const javaScriptFile = /\.[cm]?[jt]sx?$/i;

/** The file access a checker's applyFix is given. */
interface FixFiles {
  readFile(file: string): string;
  writeFile(file: string, text: string): void;
}

// Syntax messages of the file, parsed as its extension says (.tsx and .jsx included). Other files
// have none.
function syntaxMessages(file: string, text: string | undefined): string[] {
  if (!javaScriptFile.test(file) || text === undefined) return [];
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, false);
  return (source.parseDiagnostics ?? []).map((diagnostic) => {
    const { line } = source.getLineAndCharacterOfPosition(diagnostic.start ?? 0);
    return `${ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ')} at line ${line + 1}`;
  });
}

// Line numbers move with every edit, so diagnostics are compared by message text and count.
function messageText(message: string): string {
  return message.replace(/ at line \d+$/, '');
}

// Returns the first syntax error `after` has beyond those already in `before`, or undefined.
function introducedSyntaxError(
  file: string,
  before: string | undefined,
  after: string | undefined,
): string | undefined {
  return firstNewMessage(syntaxMessages(file, before), syntaxMessages(file, after));
}

function firstNewMessage(before: readonly string[], after: readonly string[]): string | undefined {
  const remaining = new Map<string, number>();
  for (const message of before) {
    const key = messageText(message);
    remaining.set(key, (remaining.get(key) ?? 0) + 1);
  }
  for (const message of after) {
    const key = messageText(message);
    if (!remaining.get(key)) return message;
    remaining.set(key, (remaining.get(key) ?? 0) - 1);
  }
}

function bindingMessages(file: string, text: string): string[] {
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  ts.bindSourceFile(source, {});
  const messages = (source.bindDiagnostics ?? []).map((diagnostic) =>
    ts.flattenDiagnosticMessageText(diagnostic.messageText, ' '),
  );
  // The binder also merges overloads. Count each extra implementation, excluding signatures.
  const implementations = new Map<ts.Symbol, ts.SyntaxKind>();
  function visit(node: Node): void {
    if (
      (ts.isFunctionDeclaration(node) || ts.isMethodDeclaration(node) || ts.isConstructorDeclaration(node)) &&
      node.body &&
      node.symbol
    ) {
      if (implementations.get(node.symbol) === node.kind)
        messages.push(`duplicate implementation of ${node.name?.getText(source) ?? 'constructor'}`);
      else implementations.set(node.symbol, node.kind);
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  return messages;
}

function bindingError(file: string, before: string | undefined, after: string): string | undefined {
  if (!javaScriptFile.test(file)) return;
  const messages = bindingMessages(file, after);
  if (!messages.length) return;
  return firstNewMessage(before === undefined ? [] : bindingMessages(file, before), messages);
}

function refusalReason(file: string, syntaxError: string): string {
  return `${file}: the fix would introduce a syntax error (${syntaxError}), so the file was not changed`;
}

function explainPassLimit<Refused extends { reason: string }>(
  deferred: readonly Refused[],
  passLimit: number,
): Refused[] {
  return deferred.map((refused) => ({
    ...refused,
    reason: `${refused.reason} (stopped after reaching the ${passLimit}-pass fix convergence limit; rerun fix to continue)`,
  }));
}

// Runs `applyFix` but holds its writes back until every file has passed the syntax check, so a
// refused fix writes nothing. `readFile`/`writeFile` are the accessors the checker's applyFix
// takes.
function applyFixSafely<Fix, Options extends unknown[], Result extends { error?: unknown }>(
  applyFix: (fix: Fix, files: FixFiles, ...options: Options) => Result,
  fix: Fix,
  { readFile, writeFiles }: Pick<FixFiles, 'readFile'> & { writeFiles(updates: readonly FileUpdate[]): void },
  ...options: Options
): Result | { error: string } {
  const originals = new Map<string, string>();
  const pending = new Map<string, string>();
  const result = applyFix(
    fix,
    {
      readFile(file: string): string {
        const staged = pending.get(file);
        if (staged !== undefined) return staged;
        const text = readFile(file);
        if (!originals.has(file)) originals.set(file, text);
        return text;
      },
      writeFile: (file: string, text: string) => {
        pending.set(file, text);
      },
    },
    ...options,
  );
  if (result.error) return result;
  for (const [file, text] of pending) {
    const syntaxError = introducedSyntaxError(file, originals.get(file), text);
    if (syntaxError) return { error: refusalReason(file, syntaxError) };
    const conflict = bindingError(file, originals.get(file), text);
    if (conflict) return { error: file + ': the fix would introduce a binding conflict (' + conflict + ')' };
  }
  if (pending.size) {
    writeFiles(Array.from(pending, ([file, after]) => ({ file, before: originals.get(file), after })));
  }
  return result;
}

export { applyFixSafely, bindingError, explainPassLimit, introducedSyntaxError, refusalReason };
