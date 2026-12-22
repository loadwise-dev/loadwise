import { createHash } from 'node:crypto';
import { syntaxBatch } from '../system/syntax-engine.js';
import type { FileUpdate } from '../types/fix-run.js';
export { needsFixReview } from './review-fix-mode.js';
// Safety net for every generated fix: the new text of a JavaScript or TypeScript file must not parse worse than the
// original did. A builder bug that leaves a stray token then refuses that file instead of breaking the project.

const javaScriptFile = /\.[cm]?[jt]sx?$/i;
// A fix run asks about the same texts again in every trial. The answers are small; past this many they start over.
const rememberedDiagnosesLimit = 50_000;

/** The file access a checker's applyFix is given. */
interface FixFiles {
  readFile(file: string): string;
  writeFile(file: string, text: string): void;
}

interface SourceText {
  file: string;
  text: string | undefined;
}

interface Diagnosis {
  syntax: string[];
  binding: string[];
}

// The engine's answer for each text asked about so far, by file and text digest.
const diagnoses = new Map<string, Diagnosis>();

function diagnosisKey(file: string, text: string): string {
  return file + '\0' + createHash('sha256').update(text).digest('base64');
}

// Asks the engine about every text not yet diagnosed in one request, so that checking the files of a fix run costs
// one request per step instead of one per file. Other files than JavaScript and TypeScript have no diagnostics.
function diagnoseTexts(sources: readonly SourceText[]): void {
  const pending = new Map<string, { file: string; text: string; bind: true }>();
  for (const { file, text } of sources) {
    if (text === undefined || !javaScriptFile.test(file)) continue;
    const key = diagnosisKey(file, text);
    if (!diagnoses.has(key)) pending.set(key, { file, text, bind: true });
  }
  if (!pending.size) return;
  if (diagnoses.size > rememberedDiagnosesLimit) diagnoses.clear();
  const answers = syntaxBatch('diagnostics', [...pending.values()]);
  for (const [index, key] of [...pending.keys()].entries()) {
    const answer = answers[index];
    if (answer instanceof Error) throw answer;
    diagnoses.set(key, {
      syntax: answer.syntax.map(({ message, line }) => `${message} at line ${line}`),
      binding: answer.binding ?? [],
    });
  }
}

function diagnosisOf(file: string, text: string): Diagnosis {
  const key = diagnosisKey(file, text);
  if (!diagnoses.has(key)) diagnoseTexts([{ file, text }]);
  const diagnosis = diagnoses.get(key);
  if (!diagnosis) throw new Error(`The Go engine returned no diagnostics for ${file}.`);
  return diagnosis;
}

// Syntax messages of the file, parsed as its extension says (.tsx and .jsx included). Other files
// have none.
function syntaxMessages(file: string, text: string | undefined): string[] {
  if (!javaScriptFile.test(file) || text === undefined) return [];
  return diagnosisOf(file, text).syntax;
}

/** How many syntax errors the text has, parsed as its file name says. */
function syntaxErrorCount(file: string, text: string): number {
  return syntaxMessages(file, text).length;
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
  diagnoseTexts([
    { file, text: before },
    { file, text: after },
  ]);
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

// The binder's conflicts, and each extra implementation of a function, method or constructor: the binder merges
// overloads, so a second body is not a conflict to it.
function bindingMessages(file: string, text: string): string[] {
  return diagnosisOf(file, text).binding;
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
  diagnoseTexts(
    Array.from(pending, ([file, text]) => [
      { file, text: originals.get(file) },
      { file, text },
    ]).flat(),
  );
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

export {
  applyFixSafely,
  bindingError,
  diagnoseTexts,
  explainPassLimit,
  introducedSyntaxError,
  refusalReason,
  syntaxErrorCount,
};
