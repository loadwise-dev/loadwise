import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createInterface } from 'node:readline';
import {
  byLanguage,
  nonJsLanguages,
  parameterListId,
  parameterSlotId,
  rulesFor,
} from '../../polyglot/maintainability/rules.js';
import { createDuplicateIndex } from './polyglot-duplicates.js';
import { createLargeGoRetry } from './polyglot-large-go.js';
import {
  syntaxError,
  compatibilityMatch,
  retryCompatibility,
  parseAstGrepMatch,
} from '../shared/analysis/polyglot-compatibility.js';
import { resolveAstGrepBinary } from '../performance/polyglot.js';
import { packagePath } from '../shared/package-root.js';
import { defaultLimits } from './quality/limits.js';
import { testPathKind } from '../shared/test-paths.js';
import type { AstGrepMatch } from '../performance/types/ast-grep-match.js';
import type { LocatedFinding } from './types/module-graph.js';
import type { DuplicateIndex, PolyglotAnalysis, SpannedMatch, UnparsableFile } from './types/polyglot-scan.js';
import { isRecord } from '../shared/system/is-record.js';
import { relativePosix } from '../shared/system/posix-path.js';
import { CliUsageError } from '../shared/system/sentry.js';

// What one language's scan needs besides its files.
interface LanguageScan {
  language: string;
  rules: string;
}

interface ParserBatch extends LanguageScan {
  args: string[];
}

// Where a scan puts what it finds.
interface ScanSinks {
  findings: LocatedFinding[];
  duplicates: DuplicateIndex;
  unparsable: UnparsableFile[];
  parameterLimit(file: string): number;
  retryLargeGo: ReturnType<typeof createLargeGoRetry>;
}

interface FileMatches {
  root: string;
  file: string;
  matches: AstGrepMatch[];
  debuggerEvidenceComplete?: boolean;
}

interface PolyglotRequest {
  root: string;
  files: readonly string[];
  includeDuplicates?: boolean;
  parameterLimit?: (file: string) => number;
}

function hasRangeEnd(match: AstGrepMatch): match is SpannedMatch {
  return 'end' in match.range;
}

const config = packagePath('polyglot/maintainability/sgconfig.yml');
// Leave room for Windows quoting, the executable path, and the environment-independent command
// prefix.
const maxCommandUnits = 28000;
const maxFilesPerBatch = 400;
const maxDebuggerMatchesPerFile = 128;
const pythonDebuggerRule = 'python-interactive-debugger';

function hasLocalPdb(root: string, file: string): boolean {
  const project = path.resolve(root);
  let directory = path.dirname(path.resolve(project, file));
  // Different launch styles put either the script directory or a package ancestor on sys.path.
  while (true) {
    const relative = path.relative(project, directory);
    if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return true;
    if (
      ['pdb.py', 'pdb.pyc', 'pdb/__init__.py', 'pdb/__init__.pyc'].some((name) =>
        fs.existsSync(path.join(directory, name)),
      )
    )
      return true;
    if (!relative) return false;
    directory = path.dirname(directory);
  }
}

function addPythonDebuggerFindings({ root, file, matches }: FileMatches, findings: LocatedFinding[]): void {
  if (
    /(?:^|\/)(?:tests?|testing|scripts?|tools?|debug|dev|examples|fixtures)\/|_test\.py$|(?:^|\/)(?:test_[^/]*|__main__|conftest|debug)\.py$/i.test(
      file,
    )
  )
    return;
  const calls = matches.filter(({ ruleId }) => ruleId === 'python-debugger-call');
  if (!calls.length) return;
  const imports = matches.filter(({ ruleId }) => ruleId === 'python-debugger-import');
  const hasStdlibImport = imports.length > 0 && !hasLocalPdb(root, file);
  const guards = matches.filter(({ ruleId }) => ruleId === 'python-debugger-script-guard');
  const wildcardImportEnd = matches.reduce(
    (end, match) =>
      match.ruleId === 'python-debugger-wildcard-import' ? Math.max(end, match.range.byteOffset.end) : end,
    -1,
  );
  const possibleShadows = new Set<string>();
  for (const match of matches) {
    if (match.ruleId !== 'python-debugger-binding') continue;
    if (
      match.text !== 'breakpoint' &&
      imports.some(
        ({ range }) =>
          range.byteOffset.start <= match.range.byteOffset.start && range.byteOffset.end >= match.range.byteOffset.end,
      )
    )
      continue;
    possibleShadows.add(match.text);
  }
  for (const call of calls) {
    const name = call.text;
    const offset = call.range.byteOffset.start;
    if (possibleShadows.has(name)) continue;
    if (name !== 'breakpoint') {
      if (
        !hasStdlibImport ||
        !imports.some(
          ({ range, text }) =>
            text === name && range.byteOffset.end < offset && range.byteOffset.start > wildcardImportEnd,
        )
      )
        continue;
    } else if (wildcardImportEnd !== -1) {
      continue;
    }
    if (
      guards.some(({ range }) => range.byteOffset.start <= offset && range.byteOffset.end >= call.range.byteOffset.end)
    )
      continue;
    const { line, column } = call.range.start;
    findings.push({
      file,
      line: line + 1,
      column: column + 1,
      ruleId: pythonDebuggerRule,
      message: 'This Python call enters an interactive debugger and can pause production work.',
    });
  }
}

const generatedName = /(?:(?:^|\/)(?:generated|__generated__)\/)|(?:(?:^|[._])(?:generated|gen|g)\.[^.]+$)/i;
const generatedMarker =
  /^\s*<?(?:@generated\b|(?:code\s+)?generated by\b|code\s+generated\b[^\n]*\bdo\s+not\s+edit\.?|auto[- ]?generated\b)/i;

function readLineComment(
  source: string,
  index: number,
  prefixLength: number,
  docChars: RegExp,
): { comment: string; nextIndex: number } {
  const end = source.indexOf('\n', index + prefixLength);
  const raw = source.slice(index + prefixLength, end === -1 ? source.length : end);
  return { comment: raw.replace(docChars, ''), nextIndex: end === -1 ? source.length : end + 1 };
}

function readBlockComment(source: string, index: number, nested: boolean): { comment: string; nextIndex: number } {
  if (!nested) {
    const end = source.indexOf('*/', index + 2);
    const raw = source.slice(index + 2, end === -1 ? source.length : end);
    return {
      comment: raw.replaceAll(/^[^\S\r\n\u2028\u2029]*[*!]+/gm, ''),
      nextIndex: end === -1 ? source.length : end + 2,
    };
  }
  let cursor = index + 2;
  let depth = 1;
  while (cursor < source.length && depth > 0) {
    if (source.startsWith('/*', cursor)) {
      depth++;
      cursor += 2;
    } else if (source.startsWith('*/', cursor)) {
      depth--;
      cursor += 2;
    } else {
      cursor++;
    }
  }
  const raw = source.slice(index + 2, depth === 0 ? cursor - 2 : cursor);
  return { comment: raw.replaceAll(/^[^\S\r\n\u2028\u2029]*[*!]+/gm, ''), nextIndex: cursor };
}

function nextHeaderComment(
  source: string,
  index: number,
  nestedBlockComments: boolean,
): { comment: string; nextIndex: number } | undefined {
  if (source.startsWith('//', index)) return readLineComment(source, index, 2, /^\s*[/!]+/);
  if (source[index] === '#') return readLineComment(source, index, 1, /^\s*/);
  if (source.startsWith('/*', index)) return readBlockComment(source, index, nestedBlockComments);
  return undefined;
}

type HeaderScan = 'generated' | 'code' | 'exhausted';

/** Reports whether the leading comments carry a generated marker, or whether the text ended before the first code token. A lone trailing slash is a comment prefix cut off by the read, so it is not code yet. */
function scanGeneratedHeader(source: string, nestedBlockComments = false): HeaderScan {
  let index = 0;
  while (index < source.length) {
    while (index < source.length && /\s/.test(source[index])) index++;
    if (index >= source.length) break;
    const entry = nextHeaderComment(source, index, nestedBlockComments);
    if (!entry) return source.slice(index) === '/' ? 'exhausted' : 'code';
    if (entry.comment.split('\n').some((line) => generatedMarker.test(line))) return 'generated';
    index = entry.nextIndex;
  }
  return 'exhausted';
}

const initialHeaderBytes = 2048;
const maxHeaderBytes = 1 << 20;

async function hasGeneratedHeader(file: string, nestedBlockComments: boolean): Promise<boolean> {
  const source = await fs.promises.open(file, 'r');
  try {
    for (let size = initialHeaderBytes; size <= maxHeaderBytes; size *= 2) {
      const header = Buffer.alloc(size);
      const { bytesRead } = await source.read(header, 0, size, 0);
      const scan = scanGeneratedHeader(header.toString('utf8', 0, bytesRead), nestedBlockComments);
      if (scan !== 'exhausted' || bytesRead < size) return scan === 'generated';
    }
    return false;
  } finally {
    await source.close();
  }
}

/** Counts each parameter slot toward the innermost signature that contains it. */
function countSlotsPerSignature(signatures: readonly AstGrepMatch[], slots: readonly number[]): number[] {
  const counts = signatures.map(() => 0);
  const open: number[] = [];
  let slot = 0;
  const closeBefore = (offset: number): void => {
    for (
      let top = open.at(-1);
      top !== undefined && signatures[top].range.byteOffset.end <= offset;
      top = open.at(-1)
    ) {
      open.pop();
    }
  };
  const countSlotsBefore = (offset: number): void => {
    for (; slot < slots.length && slots[slot] < offset; slot++) {
      closeBefore(slots[slot]);
      const innermost = open.at(-1);
      if (innermost !== undefined) counts[innermost]++;
    }
  };
  signatures.forEach(({ range }, signatureIndex) => {
    countSlotsBefore(range.byteOffset.start);
    closeBefore(range.byteOffset.start);
    open.push(signatureIndex);
  });
  countSlotsBefore(Infinity);
  return counts;
}

// Test files in the languages the parameter limit covers: pytest modules and conftest, Go `_test.go`, JUnit and
// xUnit classes, Maven and Gradle test roots. Test functions take fixtures by name rather than from a caller.
const polyglotTestFile =
  /(?:^|\/)(?:test_[^/]*\.py|[^/]*_test\.(?:py|go)|conftest\.py|[^/]+(?:Tests?|IT)\.(?:java|cs))$|(?:^|\/)src\/test\//;
// FastAPI fills `Depends(...)` and `Security(...)` parameters, whatever function declares them.
const injectedPythonParameter = /\b(?:Depends|Security)\s*\(/;

function isPolyglotTestFile(file: string): boolean {
  return Boolean(testPathKind(file)) || polyglotTestFile.test(file);
}

// Java annotations (`@RequestParam`) and C# attributes (`[FromQuery]`) hand the parameter to a framework.
const javaInjectedParameter =
  /@(?:\w+\.)*(?:RequestParam|RequestHeader|PathVariable|RequestBody|CookieValue|RequestPart|ModelAttribute|RequestAttribute|SessionAttribute|Autowired|Value|PathParam|QueryParam|HeaderParam|FormParam|CookieParam|Context)\b/;
const csharpInjectedParameter =
  /\[\s*(?:\w+\.)*(?:FromQuery|FromRoute|FromBody|FromForm|FromHeader|FromServices|FromKeyedServices|AsParameters)(?:Attribute)?\b/;

function isCallerSuppliedSlot(extension: string, slot: AstGrepMatch): boolean {
  if (extension === '.java') return !javaInjectedParameter.test(slot.text);
  if (extension === '.cs') return !csharpInjectedParameter.test(slot.text);
  if (extension === '.py') return !injectedPythonParameter.test(slot.text);
  return true;
}

/** The byte offset of the first top-level `*` or `**` in a Python parameter list; keyword-only parameters follow it. */
function pythonStarOffset(signature: AstGrepMatch): number | undefined {
  const { text } = signature;
  let depth = 0;
  let quote = '';
  let previous = '';
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === '\\') index++;
      else if (text.startsWith(quote, index)) {
        index += quote.length - 1;
        quote = '';
      }
      continue;
    }
    // A comment is not code, so the `*` after `# options` still follows the `(` or `,` before the comment.
    if (character === '#') {
      while (index + 1 < text.length && text[index + 1] !== '\n') index++;
      continue;
    }
    if (character === '"' || character === "'") {
      const triple = character.repeat(3);
      quote = text.startsWith(triple, index) ? triple : character;
      index += quote.length - 1;
    } else if ('([{'.includes(character)) depth++;
    else if (')]}'.includes(character)) depth--;
    else if (character === '*' && depth === 1 && (previous === '(' || previous === ','))
      return signature.range.byteOffset.start + Buffer.byteLength(text.slice(0, index));
    if (!/\s/.test(character)) previous = character;
  }
  return undefined;
}

function leadingWhitespace(line: string): number {
  return line.length - line.trimStart().length;
}

/**
 * Whether the Python function whose parameter list starts on `defLine` has a decorator. Walks up past blank lines,
 * comments, deeper-indented lines and bracket closers (a multi-line decorator call) to the previous line at the
 * function's own indentation.
 */
function hasPythonDecorator(lines: readonly string[], defLine: number): boolean {
  const indentation = leadingWhitespace(lines[defLine] ?? '');
  for (let index = defLine - 1; index >= 0; index--) {
    const line = lines[index];
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const lineIndentation = leadingWhitespace(line);
    if (lineIndentation > indentation || (lineIndentation === indentation && /^[)\]}]/.test(trimmed))) continue;
    return lineIndentation === indentation && trimmed.startsWith('@');
  }
  return false;
}

async function withoutDecoratedPythonSignatures(
  root: string,
  file: string,
  signatures: LocatedFinding[],
): Promise<LocatedFinding[]> {
  if (!signatures.length) return signatures;
  const lines = (await fs.promises.readFile(path.resolve(root, file), 'utf8')).split(/\r?\n/);
  return signatures.filter(({ line }) => !hasPythonDecorator(lines, line - 1));
}

async function recordParameterLists(
  root: string,
  file: string,
  matches: readonly AstGrepMatch[],
  limit: number,
  findings: LocatedFinding[],
): Promise<void> {
  if (generatedName.test(file) || isPolyglotTestFile(file)) return;
  const extension = path.extname(file).toLowerCase();
  const signatures = matches
    .filter(({ ruleId }) => ruleId === parameterListId)
    .sort((left, right) => left.range.byteOffset.start - right.range.byteOffset.start);
  // Keyword-only Python parameters are named at each call, so they cannot be passed in the wrong order.
  const keywordOnlyRanges =
    extension === '.py'
      ? signatures.flatMap((signature) => {
          const start = pythonStarOffset(signature);
          return start === undefined ? [] : [{ start, end: signature.range.byteOffset.end }];
        })
      : [];
  const slots = matches
    .filter(
      (match) =>
        match.ruleId === parameterSlotId &&
        isCallerSuppliedSlot(extension, match) &&
        !keywordOnlyRanges.some(
          ({ start, end }) => match.range.byteOffset.start >= start && match.range.byteOffset.start < end,
        ),
    )
    .map(({ range }) => range.byteOffset.start)
    .sort((left, right) => left - right);
  if (slots.length <= limit) return;

  const candidates: LocatedFinding[] = [];
  const counts = countSlotsPerSignature(signatures, slots);
  for (const [signatureIndex, { range }] of signatures.entries()) {
    const count = counts[signatureIndex];
    if (count <= limit) continue;
    candidates.push({
      file,
      line: range.start.line + 1,
      column: range.start.column + 1,
      ruleId: 'long-parameter-list',
      message:
        'This function takes ' +
        count +
        ' parameters (limit ' +
        limit +
        '). Group related parameters if callers can name them more clearly.',
    });
  }
  // A decorator (`@router.get`, `@click.command`, `@pytest.fixture`) registers the function with a framework that
  // supplies its arguments.
  const longSignatures =
    extension === '.py' ? await withoutDecoratedPythonSignatures(root, file, candidates) : candidates;
  if (longSignatures.length && !(await hasGeneratedHeader(path.resolve(root, file), extension === '.rs')))
    findings.push(...longSignatures);
}

async function recordFileMatches(
  binary: string,
  { language, rules }: LanguageScan,
  { root, file, matches, debuggerEvidenceComplete = true }: FileMatches,
  { findings, duplicates, unparsable, parameterLimit }: ScanSinks,
): Promise<void> {
  let completeMatches: AstGrepMatch[] | undefined = matches;
  const error = matches.find(syntaxError);
  if (error) {
    completeMatches = await retryCompatibility(
      binary,
      config,
      async () => rules,
      path.resolve(root, file),
      matches.filter(compatibilityMatch),
    );
    if (!completeMatches) {
      const { line, column } = error.range.start;
      // A file the parser rejects is skipped and listed; it must not cost the report on the rest of
      // the project.
      unparsable.push({ file, parseError: `${file}:${line + 1}:${column + 1} ${error.message}` });
      return;
    }
  }
  for (const match of completeMatches) {
    if (compatibilityMatch(match)) continue;
    if (
      match.ruleId.startsWith('python-debugger-') ||
      match.ruleId === parameterListId ||
      match.ruleId === parameterSlotId
    )
      continue;
    if (match.ruleId === 'duplicate-body-candidate') {
      if (hasRangeEnd(match)) duplicates.add(language, file, match);
    } else {
      const { line: row, column } = match.range.start;
      findings.push({ file, line: row + 1, column: column + 1, ruleId: match.ruleId, message: match.message });
    }
  }
  if (language === 'Python' && debuggerEvidenceComplete)
    addPythonDebuggerFindings({ root, file, matches: completeMatches }, findings);
  await recordParameterLists(root, file, completeMatches, parameterLimit(file), findings);
}

function compactDebuggerMatch({ file, ruleId, range, message, text }: AstGrepMatch): AstGrepMatch {
  // Keep only the identifier that the call uses or the import supplies.
  let evidence = '';
  if (ruleId === 'python-debugger-binding') evidence = text;
  if (ruleId === 'python-debugger-import') evidence = text.startsWith('from') ? 'set_trace' : 'pdb';
  if (ruleId === 'python-debugger-call') evidence = text.match(/^\w+/)?.[0] ?? '';
  return { file, ruleId, range, message, text: evidence };
}

async function scanBatch(
  binary: string,
  { args, language, rules }: ParserBatch,
  { root, files, ...sinks }: ScanSinks & { root: string; files: readonly string[] },
): Promise<void> {
  const languageRules = byLanguage.get(language);
  if (!languageRules) throw new Error('Unsupported non-JavaScript language: ' + language);
  const { parser } = languageRules;
  const relative = (filename: string) => relativePosix(root, path.resolve(root, filename));
  const expected = new Set(files);
  const scanned = new Set<string>();
  const matchesByFile = new Map<string, AstGrepMatch[]>();
  const debuggerMatches = new Map<string, number>();
  const unverified = new Map<string, string | undefined>();
  let failure: string | undefined;
  let summary = false;
  const child = spawn(binary, [...args, ...files], { cwd: root, windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'] });
  async function matches() {
    for await (const line of createInterface({ input: child.stdout, crlfDelay: Infinity })) {
      let match = parseAstGrepMatch(line);
      if (!match) continue;
      const file = relative(match.file);
      if (!expected.has(file)) throw new Error('Unexpected parser result for ' + file);
      if (match.ruleId.startsWith('python-debugger-')) {
        const count = (debuggerMatches.get(file) ?? 0) + 1;
        debuggerMatches.set(file, count);
        if (count > maxDebuggerMatchesPerFile) continue;
        match = compactDebuggerMatch(match);
      }
      const fileMatches = matchesByFile.get(file) ?? [];
      fileMatches.push(match);
      matchesByFile.set(file, fileMatches);
    }
  }
  async function status() {
    for await (const line of createInterface({ input: child.stderr, crlfDelay: Infinity })) {
      const event = /^sg: entity\|file\|(.+): (?:language=(\w+),appliedRuleCount=(\d+)|skipped=(\w+))$/.exec(line);
      if (event) {
        const file = relative(event[1]);
        if (
          expected.has(file) &&
          ((event[2]?.toLowerCase() === parser.toLowerCase() && Number(event[3]) > 0) || event[4] === 'emptyFile')
        )
          scanned.add(file);
        else if (expected.has(file)) unverified.set(file, event[4]);
        else failure ||= 'Could not verify ' + file + ' with the ' + parser + ' parser.';
      } else if (line.startsWith('sg: summary|file: scannedFileCount=')) summary = true;
      else if (line.trim() && !line.startsWith('sg: ')) failure ||= line.trim();
    }
  }
  try {
    const [[code, signal]] = await Promise.all([once(child, 'close'), matches(), status()]);
    if (failure || code !== 0) throw new Error(failure || 'Parser failed: ' + (signal || code));
    if (!summary) throw new Error('Parser omitted its scan summary.');
    for (const file of expected)
      if (!scanned.has(file) && !unverified.has(file)) throw new Error('No parser result for ' + file);
  } catch (error) {
    if (child.exitCode === null && child.signalCode === null) child.kill();
    throw error;
  }
  // Discard any partial path matches. Process each retry separately so only
  // one large file's matches need to be held in memory at a time.
  async function recordSkippedFile(file: string, skipped: string | undefined) {
    if (skipped === 'fileTooLarge' && language === 'Go') {
      // A file removed or made unreadable after the first pass is still unverified.
      const matches = await sinks.retryLargeGo(rules, path.resolve(root, file)).catch(() => undefined);
      if (matches) return recordFileMatches(binary, { language, rules }, { root, file, matches }, sinks);
    }
    const reason =
      skipped === 'fileTooLarge'
        ? 'The file exceeds the ' + parser + ' parser size limit.'
        : 'Could not verify this file with the ' + parser + ' parser.';
    sinks.unparsable.push({ file, parseError: `${file}: ${reason}` });
  }
  for (const [file, skipped] of unverified) await recordSkippedFile(file, skipped);
  let incompleteDebuggerFiles = 0;
  for (const [file, matches] of matchesByFile) {
    if (unverified.has(file)) continue;
    const debuggerEvidenceComplete = (debuggerMatches.get(file) ?? 0) <= maxDebuggerMatchesPerFile;
    if (!debuggerEvidenceComplete) incompleteDebuggerFiles++;
    await recordFileMatches(binary, { language, rules }, { root, file, matches, debuggerEvidenceComplete }, sinks);
  }
  if (incompleteDebuggerFiles)
    process.stderr.write(
      `Note: Python debugger evidence exceeded the per-file limit for ${incompleteDebuggerFiles} file(s).\n`,
    );
}

// Windows refuses to start a binary whose path exceeds MAX_PATH, which surfaces as ENOENT. Report the
// batch as unparsed so the checker ends with incomplete coverage instead of an unexpected error.
async function scanBatchOrSkip(
  binary: string,
  scan: ParserBatch,
  sinks: ScanSinks & { root: string; files: readonly string[] },
): Promise<void> {
  try {
    await scanBatch(binary, scan, sinks);
  } catch (error) {
    if (!isRecord(error)) throw error;
    const { code, syscall } = error;
    if ((code !== 'ENOENT' && code !== 'ENAMETOOLONG') || typeof syscall !== 'string' || !syscall.startsWith('spawn'))
      throw error;
    const reason = `could not start the ast-grep parser at ${binary} (${code}); a path over the platform limit can cause this`;
    for (const file of sinks.files) sinks.unparsable.push({ file, parseError: `${file}: ${reason}` });
  }
}

async function analyzePolyglot({
  root,
  files,
  includeDuplicates = true,
  parameterLimit = () => defaultLimits.longParameterCount,
}: PolyglotRequest): Promise<PolyglotAnalysis> {
  const groups = new Map<string, string[]>();
  for (const file of new Set(files)) {
    const language = nonJsLanguages[path.extname(file).toLowerCase()];
    if (!language) throw new Error('Unsupported non-JavaScript extension: ' + file);
    const languageFiles = groups.get(language) ?? [];
    languageFiles.push(file);
    groups.set(language, languageFiles);
  }
  const findings: LocatedFinding[] = [];
  const unparsable: UnparsableFile[] = [];
  const languageCounts: Record<string, number> = {};
  if (!groups.size) return { findings, languageCounts, unparsable };
  const binary = await resolveAstGrepBinary();
  if (!binary) {
    process.stderr.write(
      'Note: the ast-grep binary is not installed; skipping non-JavaScript maintainability checks.\n',
    );
    return { findings, languageCounts, unparsable };
  }
  const duplicates = createDuplicateIndex();
  const sinks = { findings, duplicates, unparsable, parameterLimit, retryLargeGo: createLargeGoRetry(binary, config) };
  for (const [language, inputs] of groups) {
    const rules = rulesFor(language, { includeDuplicates });
    const args = [
      'scan',
      '--config',
      config,
      '--inline-rules',
      rules,
      '--custom-languages',
      'ignore',
      '--json=stream',
      '--inspect=entity',
      '--',
    ];
    const used = [binary, ...args].reduce((size, argument) => size + argument.length * 2 + 3, 0);
    const budget = maxCommandUnits - used;
    let batch: string[] = [];
    let current = 0;
    for (const file of inputs) {
      const units = file.length * 2 + 3;
      if (units > budget) throw new CliUsageError('Input path exceeds the parser command size limit: ' + file);
      if (current + units > budget || batch.length === maxFilesPerBatch) {
        await scanBatchOrSkip(binary, { args, language, rules }, { root, files: batch, ...sinks });
        batch = [];
        current = 0;
      }
      batch.push(file);
      current += units;
    }
    await scanBatchOrSkip(binary, { args, language, rules }, { root, files: batch, ...sinks });
    languageCounts[language] = inputs.length;
  }
  for (const group of duplicates.findings()) findings.push(group);
  findings.sort(
    (left, right) =>
      left.file.localeCompare(right.file) ||
      left.line - right.line ||
      left.column - right.column ||
      left.ruleId.localeCompare(right.ruleId),
  );
  // ast-grep reports files in the order its threads finish, so list the skipped ones in input order.
  const inputPosition = new Map(files.map((file, index) => [file, index]));
  unparsable.sort((left, right) => (inputPosition.get(left.file) ?? 0) - (inputPosition.get(right.file) ?? 0));
  return { findings, languageCounts, unparsable };
}

export { analyzePolyglot, nonJsLanguages, scanBatchOrSkip };
