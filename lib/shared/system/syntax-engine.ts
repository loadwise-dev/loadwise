// The Go engine's `syntax` scan kind (engine/internal/syntaxops): the parser, binder and checker questions Node asks
// about texts it holds. Operations are sent in batches to one engine session, which keeps the programs of a fix run.
// Offsets are UTF-16 code units, as JavaScript counts them.
import { engineBinary } from './go-binary.js';
import { scanOnce, startEngineRun } from './engine-session.js';
import { packageRoot } from '../package-root.js';
import type { TextEdit } from '../types.js';

// The request shape of engine/internal/protocol, as go-engine.ts sends it.
const protocolVersion = 4;

interface ImportEdit {
  moduleSpecifier: string;
  named?: readonly string[];
  defaultName?: string;
  namespaceName?: string;
  isTypeOnly?: boolean;
}

interface FileText {
  file: string;
  /** Null for a file that does not exist. */
  text: string | null;
}

interface AnchorLocation {
  /** An absolute path. */
  file: string;
  line: number;
  column?: number;
}

interface Anchor {
  declarationPath: string[];
  contextFingerprint?: string;
  statementLine?: string;
}

interface StyleStatement {
  end: number;
  closesAfter: boolean;
  newLineAfter: boolean;
  nextCharacter: string;
}

interface ImportedCall {
  module: string;
  exported: string;
  member?: string;
}

interface SyntaxOperations {
  diagnostics: {
    input: { file: string; text: string; bind?: boolean };
    output: { syntax: { message: string; line: number }[]; binding?: string[] };
  };
  /** Every path is absolute. */
  types: {
    input: { directory: string; originals: FileText[]; candidates: FileText[]; run?: string };
    output: { refusals: { file: string; diagnostic: string }[]; unchecked: { file: string; reason: string }[] };
  };
  /** The config and every file are absolute paths. `roots` is null for a config the check cannot run with. */
  projectErrors: {
    input: { config: string; overrides: FileText[]; run?: string };
    output: { roots: string[] | null; errors: { code: number; message: string }[] };
  };
  importBlock: { input: { text: string }; output: { edits: Required<ImportEdit>[] | null } };
  mergeImports: {
    input: { file: string; text: string; edits: readonly ImportEdit[] };
    output: { textEdits: TextEdit[]; matchesImport: boolean; leadingHeader: boolean };
  };
  combineBindings: {
    input: { ruleId: 'unused-import' | 'unused-export'; before: string; afters: string[] };
    output: { after: string | null };
  };
  formatSiblings: {
    input: { file: string; text: string; formatted: string; rangeStart: number; rangeEnd: number };
    output: { text: string | null };
  };
  /** Rows are zero-based. */
  fileStyle: {
    input: { file: string; text: string };
    output: {
      syntaxErrors: number;
      lineCount: number;
      insideText: number[];
      nodeStartRows: number[];
      statements: StyleStatement[];
      strings: { start: number; end: number }[];
    };
  };
  tsconfig: {
    input: { config: string };
    output: { files: string[] | null; extendedFiles: string[]; hasReferences: boolean };
  };
  anchors: {
    input: { locations: AnchorLocation[]; texts?: Record<string, string>; independent?: boolean };
    output: { anchors: Anchor[] };
  };
  importedCalls: {
    input: { file: string; text: string; lines: number[] };
    output: { calls: ImportedCall[][] };
  };
  reviewDirectives: {
    input: { file: string; text: string };
    output: { directives: { ruleId: string; line: number }[] };
  };
  scopes: {
    input: { file: string; text: string; locations: { line: number; column: number }[] };
    output: { scopes: string[][] };
  };
}

type SyntaxOperationName = keyof SyntaxOperations;
type SyntaxInput<Name extends SyntaxOperationName> = SyntaxOperations[Name]['input'];
type SyntaxOutput<Name extends SyntaxOperationName> = SyntaxOperations[Name]['output'];

interface Answer<Result> {
  result?: Result;
  error?: string;
}

interface Reply<Result> {
  kind: string;
  version?: number;
  scan?: string;
  message?: string;
  result?: { answers: Answer<Result>[] };
}

// Asked once or twice by a command that then ends, so they get a process that has exited when they return: a session
// left behind keeps the project folder in use for a moment after the command, which Windows will not delete.
const oneShotOperations: ReadonlySet<string> = new Set(['anchors', 'importedCalls', 'reviewDirectives', 'tsconfig']);

function requestAnswers<Result>(name: string, ops: readonly object[]): Answer<Result>[] {
  const request = (input: string) =>
    oneShotOperations.has(name) ? scanOnce(engineBinary(), input) : startEngineRun(engineBinary(), input).wait();
  const run = request(
    JSON.stringify({
      version: protocolVersion,
      currentDirectory: process.cwd(),
      pillars: [],
      omitInputs: true,
      packageRoot,
      jobs: [],
      scans: [{ kind: 'syntax', payload: { ops } }],
    }),
  );
  if (run.error) throw new Error(`The Go engine did not start (${run.error.message}).`);
  const replies: Reply<Result>[] =
    run.status === 0
      ? run.stdout
          .split('\n')
          .filter(Boolean)
          .map((line) => JSON.parse(line))
      : [];
  const answer = replies.find((reply) => reply.scan === 'syntax');
  if (
    replies[0]?.version !== protocolVersion ||
    answer?.kind !== 'scan' ||
    answer.result?.answers.length !== ops.length
  )
    throw new Error(
      answer?.message ?? `The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()} Rebuild the engine.`,
    );
  return answer.result.answers;
}

/** One operation per input, in one request. An operation that failed answers with its error. */
function syntaxBatch<Name extends SyntaxOperationName>(
  name: Name,
  inputs: readonly SyntaxInput<Name>[],
): (SyntaxOutput<Name> | Error)[] {
  if (!inputs.length) return [];
  const answers = requestAnswers<SyntaxOutput<Name>>(
    name,
    inputs.map((input) => ({ ...input, op: name })),
  );
  return answers.map(({ result, error }) => {
    if (result !== undefined) return result;
    return new Error(error ?? `The Go engine returned no result for ${name}.`);
  });
}

/** One operation; throws its error. */
function syntaxOperation<Name extends SyntaxOperationName>(name: Name, input: SyntaxInput<Name>): SyntaxOutput<Name> {
  const [answer] = syntaxBatch(name, [input]);
  if (answer instanceof Error) throw answer;
  return answer;
}

export { syntaxBatch, syntaxOperation };
export type { Anchor, AnchorLocation, FileText, ImportedCall, SyntaxInput, SyntaxOutput };
