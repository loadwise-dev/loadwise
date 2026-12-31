import { isUtf8 } from 'node:buffer';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { resolveAstGrepBinary } from '../../performance/polyglot.js';
import type { AstGrepMatch } from '../../performance/types/ast-grep-match.js';
import { parseAstGrepMatch } from '../analysis/polyglot-compatibility.js';
import { packagePath } from '../package-root.js';
import { childEnvironment } from '../system/child-environment.js';
import { realTarget } from '../system/real-target.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { Finding } from '../types.js';
import type { FixScopeGuard } from './fix-scope.js';
import { projectFileAccess } from './project-file-access.js';
import { relativePosix } from '../system/posix-path.js';

const debuggerRule = 'python-interactive-debugger';
const sourceLimit = 16 * 1024;
const parserTimeout = 10000;
const breakpoint = 'breakpoint()';
const replacement = 'pass';
const ignoredRow = /^[ \t]*(?:#[^\r\n]*)?$/;
const functionHeader = /^def ([A-Za-z_][A-Za-z_0-9]*)\(\):[ \t]*(?:#[^\r\n]*)?$/;
const debuggerRow = /^ {4}breakpoint\(\)[ \t]*(?:#[^\r\n]*)?$/;
const codingCookie = /^[ \t]*#.*coding[:=]/;
const unsafeNames = new Set(
  (
    'False None True __debug__ and as assert async await break breakpoint class continue def del elif else except finally ' +
    'for from global if import in is lambda nonlocal not or pass raise return try while with yield'
  ).split(' '),
);
const parserRules = [
  { id: 'preview-error', rule: { kind: 'ERROR' } },
  { id: 'preview-function', rule: { kind: 'function_definition' } },
  { id: 'preview-call', rule: { kind: 'expression_statement', regex: '^breakpoint\\(\\)$' } },
  { id: 'preview-pass', rule: { kind: 'pass_statement' } },
]
  .map((rule) => JSON.stringify({ language: 'Python', severity: 'warning', message: rule.id, ...rule }))
  .join('\n---\n');

interface PreviewOptions {
  directory: string;
  sourceHash: string;
  guard?: FixScopeGuard;
  json: boolean;
}

function sha256(source: Buffer): string {
  return createHash('sha256').update(source).digest('hex');
}

function readSource(file: string): Buffer {
  const stat = fs.lstatSync(file, { bigint: true, throwIfNoEntry: false });
  if (!stat?.isFile() || stat.nlink !== 1n || realTarget(file) !== file || stat.size > BigInt(sourceLimit))
    throw new Error('Python preview needs a small regular file without links.');
  const { O_RDONLY, O_NOFOLLOW, O_NONBLOCK } = fs.constants;
  const fileDescriptor = fs.openSync(file, O_RDONLY | (O_NOFOLLOW ?? 0) | (O_NONBLOCK ?? 0));
  try {
    const opened = fs.fstatSync(fileDescriptor, { bigint: true });
    if (
      !opened.isFile() ||
      opened.nlink !== 1n ||
      opened.dev !== stat.dev ||
      opened.ino !== stat.ino ||
      opened.size > BigInt(sourceLimit)
    )
      throw new Error('The Python preview file changed while opening it.');
    const buffer = Buffer.alloc(sourceLimit + 1);
    let length = 0;
    while (length < buffer.length) {
      const bytes = fs.readSync(fileDescriptor, buffer, length, buffer.length - length, null);
      if (!bytes) break;
      length += bytes;
    }
    const source = buffer.subarray(0, length);
    if (length > sourceLimit || !isUtf8(source) || source.includes(0))
      throw new Error('Python preview needs exact UTF-8 source bytes.');
    return source;
  } finally {
    fs.closeSync(fileDescriptor);
  }
}

function parseSnapshot(binary: string, source: Buffer): AstGrepMatch[] {
  const parsed = spawnSync(
    binary,
    [
      'scan',
      '--config',
      packagePath('polyglot/maintainability/sgconfig.yml'),
      '--inline-rules',
      parserRules,
      '--custom-languages',
      'ignore',
      '--json=stream',
      '--stdin',
    ],
    { input: source, encoding: 'utf8', windowsHide: true, timeout: parserTimeout, env: childEnvironment() },
  );
  if (parsed.error || parsed.status !== 0) throw new Error('The Python parser did not validate the preview.');
  const matches: AstGrepMatch[] = parsed.stdout
    .trim()
    .split(/\r?\n/)
    .map(parseAstGrepMatch)
    .filter((match) => match !== undefined);
  if (matches.some((match) => !match.range.byteOffset)) throw new Error('ast-grep returned an incomplete match.');
  if (
    matches.some(({ ruleId }) => ruleId === 'preview-error') ||
    matches.filter(({ ruleId }) => ruleId === 'preview-function').length !== 1
  )
    throw new Error('The Python parser rejected the preview shape.');
  return matches;
}

function requireKnownModule(source: Buffer): void {
  // Tree-sitter can recover from a missing grammar token without emitting ERROR. Recognize the entire
  // supported Python subset before trusting its matches, rather than assuming no ERROR means valid Python.
  const rows = source.toString('utf8').split(/\r?\n/);
  const executable = rows.filter((row) => !ignoredRow.test(row));
  const name = functionHeader.exec(executable[0] ?? '')?.[1];
  if (
    rows.slice(0, 2).some((row) => codingCookie.test(row)) ||
    executable.length !== 2 ||
    !name ||
    unsafeNames.has(name) ||
    !debuggerRow.test(executable[1])
  )
    throw new Error(
      'Python preview requires one zero-argument function with just a standalone breakpoint() statement.',
    );
}

async function previewPythonDebugger(
  finding: Finding,
  { directory, sourceHash, guard, json }: PreviewOptions,
): Promise<void> {
  if (finding.ruleId !== debuggerRule || !finding.file?.toLowerCase().endsWith('.py') || finding.line === undefined)
    throw new Error('This finding is outside the Python debugger preview pilot.');
  const root = realTarget(directory);
  const files = projectFileAccess([root], root);
  const file = path.resolve(root, finding.file);
  files.assertCanFix(file);
  const source = readSource(file);
  if (sha256(source) !== sourceHash) throw new Error('The saved source hash no longer matches the Python file.');
  requireKnownModule(source);
  const binary = await resolveAstGrepBinary();
  if (!binary) throw new Error('Python preview requires the optional ast-grep scanner.');
  const calls = parseSnapshot(binary, source).filter(({ ruleId }) => ruleId === 'preview-call');
  const call = calls[0];
  if (
    calls.length !== 1 ||
    call.range.start.line + 1 !== finding.line ||
    call.range.start.column + 1 !== finding.column ||
    call.text !== breakpoint
  )
    throw new Error('The saved finding no longer identifies one standalone Python debugger call.');
  const { start, end } = call.range.byteOffset;
  if (
    !Number.isSafeInteger(start) ||
    start < 0 ||
    end !== start + Buffer.byteLength(breakpoint) ||
    end > source.length ||
    source.toString('utf8', start, end) !== breakpoint
  )
    throw new Error('The parser byte range does not match the original Python source.');
  const relative = relativePosix(root, file);
  const change = { file: relative, line: finding.line, before: breakpoint, after: replacement };
  if (guard && !guard.allowsChange(change))
    throw new Error('The Python preview extends outside the verified changed lines or workspace.');
  const candidate = Buffer.concat([source.subarray(0, start), Buffer.from(replacement), source.subarray(end)]);
  const candidateMatches = parseSnapshot(binary, candidate);
  const pass = candidateMatches.filter(({ ruleId }) => ruleId === 'preview-pass');
  if (
    pass.length !== 1 ||
    pass[0].range.byteOffset.start !== start ||
    pass[0].range.byteOffset.end !== start + Buffer.byteLength(replacement) ||
    candidateMatches.some(({ ruleId }) => ruleId === 'preview-call')
  )
    throw new Error('The same Python parser did not confirm the intended replacement.');
  guard?.validateUpdates([{ file, before: source.toString('utf8'), after: candidate.toString('utf8') }]);
  if (sha256(readSource(file)) !== sourceHash)
    throw new Error('The source changed while preparing the Python preview.');
  const report = {
    id: finding.id,
    file: relative,
    line: finding.line,
    dryRun: true,
    requiresReview: true,
    sourceHash,
    edit: {
      startByte: start,
      endByte: end,
      startUtf16: source.subarray(0, start).toString('utf8').length,
      endUtf16: source.subarray(0, end).toString('utf8').length,
      before: breakpoint,
      after: replacement,
    },
  };
  if (json) console.log(JSON.stringify(report));
  else
    console.log(
      terminalSafe(
        `Review-only Python preview for ${relative}:${finding.line}\n-${breakpoint}\n+${replacement}\nReview whether the debugger or a custom breakpoint hook is intentional.`,
      ),
    );
}

export { previewPythonDebugger };
