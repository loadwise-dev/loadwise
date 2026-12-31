// Proves that a fix's output still compiles and really removes the finding it was built for.
// `verifyFix` writes a sample project, scans it with `loadwise check`, applies each automatic fix with
// `loadwise fix`, type-checks before and after, rescans, and throws an assertion error when the
// sample does not behave. Each sample is its own project, so suites run many of them at once.
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { promisify } from 'node:util';
import ts from 'typescript';
import { createTempDirectory, removeTempDirectory } from './temp-project.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { countBy, newEntries } from '../../scripts/count-delta.js';
import type { Finding } from '../../lib/shared/types.js';
import type { FileMap } from '../types/project-files.js';
import type { VerifyFixRequest } from './fix-verification-cases.js';

// Suites pass this as their `concurrency`: every sample spends its time waiting on three CLI runs.
const concurrentSamples = 8;

const cli = packagePath('dist/bin/loadwise.js');
const run = promisify(execFile);

// Samples read `process.env` without installing Node's types; declaring it keeps the check about
// the fix only.
const ambientFile = 'loadwise-verification-ambient.d.ts';
const ambientDeclarations = [
  'declare var process: { env: Record<string, string | undefined> };',
  'declare function structuredClone<T>(value: T): T;',
  'declare var console: { log(...values: unknown[]): void; warn(...values: unknown[]): void; error(...values: unknown[]): void };',
  'declare function fetch(input: unknown, init?: object): Promise<unknown>;',
  'declare var AbortSignal: { timeout(milliseconds: number): unknown };',
  'declare function setTimeout<Values extends unknown[]>(callback: (...values: Values) => void, milliseconds?: number, ...values: Values): unknown;',
  '',
].join('\n');
const sourcePattern = /\.[cm]?[jt]sx?$/i;

const checkerByReportKey: Record<string, string> = {
  performance: 'perf',
  reliability: 'rel',
  maintainability: 'maint',
  security: 'sec',
  accessibility: 'a11y',
};

interface ReportedFinding extends Finding {
  checker: string;
}

function writeProject(root: string, { pillar, ruleId, files, policy }: VerifyFixRequest) {
  const section = pillar === 'maintainability' ? 'maintainability' : 'performance';
  // A folder with no package manifest has no project for the scan to read markup from. A rule hidden by default is
  // offered its fix once the project turns it on.
  const config = { rules: { [ruleId]: 'error' }, ...(policy && { [section]: policy }) };
  const project: FileMap = {
    [ambientFile]: ambientDeclarations,
    'package.json': '{}',
    'loadwise.config.json': JSON.stringify(config),
  };
  for (const [name, contents] of Object.entries({ ...project, ...files })) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, contents);
  }
}

// The CLI exits with 1 when it has findings, so only the output tells a failed run apart.
async function loadwise(root: string, args: string[]): Promise<string> {
  try {
    const { stdout } = await run(process.execPath, [cli, ...args], {
      cwd: root,
      encoding: 'utf8',
      maxBuffer: 1 << 26,
    });
    return stdout;
  } catch (error) {
    const failure: { code?: number; stdout?: string; stderr?: string } = Object(error);
    if (failure.code === 1 && failure.stdout) return failure.stdout;
    throw new Error(`loadwise ${args.join(' ')} failed (${failure.code}): ${failure.stderr}${failure.stdout}`);
  }
}

async function scan(root: string, checkers: string, pillar: string): Promise<ReportedFinding[]> {
  const stdout = await loadwise(root, ['check', '--only', checkers, '--json', '--all-findings']);
  const report: Record<string, { findings?: Finding[] } | null> = JSON.parse(stdout);
  assert.ok(Array.isArray(report[pillar]?.findings), `${pillar} did not return a findings list`);
  return Object.entries(report).flatMap(([key, pillar]) =>
    (pillar?.findings ?? []).map((finding) => ({ ...finding, checker: checkerByReportKey[key] })),
  );
}

// Every file under the folder outside node_modules.
function walkFiles(folder: string): string[] {
  return fs.readdirSync(folder, { withFileTypes: true }).flatMap((entry) => {
    if (entry.name === 'node_modules') return [];
    const full = path.join(folder, entry.name);
    return entry.isDirectory() ? walkFiles(full) : [full];
  });
}

const compilerOptions: ts.CompilerOptions = {
  strict: true,
  noEmit: true,
  // JavaScript samples are only checked for syntax errors.
  allowJs: true,
  checkJs: false,
  jsx: ts.JsxEmit.Preserve,
  target: ts.ScriptTarget.ES2022,
  module: ts.ModuleKind.ESNext,
  moduleResolution: ts.ModuleResolutionKind.Bundler,
  experimentalDecorators: true,
  skipLibCheck: true,
  types: [],
  lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'],
};

// Parsing the DOM library for every sample would outweigh the CLI runs, so its files are parsed once.
const libraryFiles = new Map<string, ts.SourceFile>();
const compilerHost = ts.createCompilerHost(compilerOptions);
const libraryDirectory = path.dirname(ts.getDefaultLibFilePath(compilerOptions));
const readSourceFile = compilerHost.getSourceFile;
compilerHost.getSourceFile = (fileName, ...args) => {
  const cached = libraryFiles.get(fileName);
  if (cached) return cached;
  const file = readSourceFile(fileName, ...args);
  if (file && path.dirname(path.resolve(fileName)) === path.resolve(libraryDirectory)) libraryFiles.set(fileName, file);
  return file;
};

function diagnosticKeys(root: string) {
  const names = walkFiles(root).filter((file) => sourcePattern.test(path.basename(file)));
  const program = ts.createProgram(names, compilerOptions, compilerHost);
  // Includes syntactic diagnostics for JS/JSX even with checkJs disabled.
  return ts.getPreEmitDiagnostics(program).map((diagnostic) => {
    const file = diagnostic.file ? path.relative(root, diagnostic.file.fileName) : '';
    return `${file} TS${diagnostic.code} ${ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ')}`;
  });
}

// A sample reported only as a contextual note is counted with its notes; otherwise a finding that
// stays only as a note after the fix counts as removed, because the CLI no longer shows it by
// default.
function reportedCount(findings: Finding[], ruleId: string, { includeContextual }: { includeContextual: boolean }) {
  return findings.filter((finding) => finding.ruleId === ruleId && (includeContextual || !finding.contextualReason))
    .length;
}

async function applyFinding(root: string, finding: ReportedFinding) {
  const stdout = await loadwise(root, [
    'fix',
    '--only',
    finding.checker,
    '--id',
    finding.id ?? '',
    '--no-comments',
    '--no-format',
    // The type check below judges the edit, so a failed one shows as new diagnostics.
    '--no-verify-types',
    '--json',
  ]);
  const report: { applied: { id?: string }[] } = JSON.parse(stdout);
  assert.ok(
    report.applied.some(({ id }) => id === finding.id),
    `the fix should apply to the scanned text: ${stdout}`,
  );
}

// `pillar` is 'security', 'performance', 'reliability', 'accessibility' or 'maintainability'; `files` maps relative names to
// contents (package stubs under node_modules included); `policy` is the optional query or
// maintainability policy. Schema and SQL files have no type check: the rescan is their only check,
// and it reports SQL it cannot parse.
async function verifyFix(request: VerifyFixRequest) {
  const { pillar, ruleId } = request;
  const checkers = pillar === 'maintainability' ? 'maint' : 'perf,rel,sec,a11y';
  const root = createTempDirectory('loadwise-fix-verification-');
  try {
    writeProject(root, request);
    let findingsBefore = await scan(root, checkers, pillar);
    let diagnosticsBefore = countBy(diagnosticKeys(root), (key) => key);
    const automatic = (finding: ReportedFinding) =>
      finding.fix &&
      !finding.fix.requiresReview &&
      finding.fix.safety !== 'unsafe' &&
      !finding.fix.requiresExplicitSelection;
    // Use fresh IDs after each edit. A strict decrease bounds the loop even when every offset moves.
    for (;;) {
      const reported = findingsBefore.filter((finding) => finding.ruleId === ruleId);
      const fixable = reported.find(automatic) ?? reported.find((finding) => finding.fix);
      assert.ok(fixable, `${ruleId} should come with a fix`);
      await applyFinding(root, fixable);
      const diagnosticsAfter = countBy(diagnosticKeys(root), (key) => key);
      assert.deepEqual(
        newEntries(diagnosticsAfter, diagnosticsBefore),
        [],
        `the fixed ${ruleId} code has new syntax or type errors`,
      );
      const findingsAfter = await scan(root, checkers, pillar);
      const rulesBefore = countBy(findingsBefore, (finding) => finding.ruleId);
      const rulesAfter = countBy(findingsAfter, (finding) => finding.ruleId);
      const includeContextual =
        automatic(fixable) || reportedCount(findingsBefore, ruleId, { includeContextual: false }) === 0;
      const countBefore = reportedCount(findingsBefore, ruleId, { includeContextual });
      const countAfter = reportedCount(findingsAfter, ruleId, { includeContextual });
      assert.ok(
        countAfter < countBefore,
        `${ruleId} is still reported after its fix (${countBefore} before, ${countAfter} after)`,
      );
      assert.deepEqual(newEntries(rulesAfter, rulesBefore), [], `the fix of ${ruleId} introduced other findings`);
      if (!automatic(fixable) || countAfter === 0) break;
      assert.ok(
        findingsAfter.some((finding) => finding.ruleId === ruleId && automatic(finding)),
        `${ruleId} still reported after automatic fixes`,
      );
      findingsBefore = findingsAfter;
      diagnosticsBefore = diagnosticsAfter;
    }
  } finally {
    removeTempDirectory(root);
  }
}

export { concurrentSamples, verifyFix };
