// Proves that a fix builder's output still compiles and really removes the finding it was built
// for.
// `verifyFix` writes a sample project, scans it, applies one fix as `loadwise fix` does,
// type-checks before and after, rescans, and throws an assertion error when the sample does not
// behave.
import assert from 'node:assert/strict';
import { createTempDirectory, removeTempDirectory } from './temp-project.js';
import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { applyFix } from '../../lib/editor/apply-fix.js';
import {
  accessibilityAnalyzer,
  analyzeSources,
  performanceAnalyzers,
  reliabilityAnalyzer,
} from '../../lib/performance/projects.js';
import {
  attachSiteFixes as attachPerformanceFixes,
  loadBuilders as loadPerformanceBuilders,
} from '../../lib/performance/site-fix.js';

import { attachSiteFixes as attachMaintainabilityFixes } from '../../lib/maintainability/cli/site-fix.js';
import { scan as scanMaintainability } from '../../lib/maintainability/scan.js';
import { applyFix as applyMaintainabilityFix } from '../../lib/maintainability/cli/apply-fix.js';
import { applyBulkFixes } from '../../lib/shared/fix.js';
import { checkRedundantSchemaIndexes } from '../../lib/performance/index-rules/redundant-indexes.js';
import { checkSchemaFile as checkPrismaSchemaFile } from '../../lib/performance/schema/prisma-schema.js';
import { projectDialect } from '../../lib/performance/schema/project-indexes.js';
import { checkProjectMigrations } from '../../lib/performance/migrations/cli.js';
import { isMarkupFile, scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import type { Finding, FixChange } from '../../lib/shared/types.js';
import type { PerformancePolicy } from '../../lib/performance/types/performance-policy.js';
import type { SourceAnalyzer } from '../../lib/performance/types/source-analyzer.js';
import type { MaintainabilityPolicy } from '../../lib/maintainability/types/policy.js';
import { defaultLimits } from '../../lib/maintainability/quality/limits.js';
import type { FileAccessors } from '../../lib/maintainability/types/fix-files.js';
import type { FileMap } from '../types/project-files.js';
import { hasFix } from '../types/findings.js';
import type { FixableFinding } from '../types/findings.js';
import type { VerifyFixRequest } from '../types/fix-verification.js';
import * as securityAnalyzeModule from '../../lib/security/analyze.js';
import { countBy, newEntries } from '../../scripts/count-delta.js';

await loadPerformanceBuilders();

// Performance, reliability, accessibility and security rules share one program run; each rule id is
// reported by exactly one pillar's analyzer, so one run serves every pillar's samples.
const sourceAnalyzers: SourceAnalyzer[] = [
  ...performanceAnalyzers,
  reliabilityAnalyzer,
  accessibilityAnalyzer,
  {
    pillar: 'security',
    analyzeFile: securityAnalyzeModule.analyzeFile,
  },
];
const maintainabilityPolicy: MaintainabilityPolicy = {
  exclude: [],
  boundaries: [],
  placement: [],
  limits: defaultLimits,
};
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
const sourcePattern = /\.[cm]?[jt]sx?$/;

function writeProject(root: string, files: FileMap) {
  for (const [name, contents] of Object.entries({ [ambientFile]: ambientDeclarations, ...files })) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, contents);
  }
}

function isScannedSource(name: string) {
  return sourcePattern.test(name) && !name.endsWith('.d.ts') && !name.split('/').includes('node_modules');
}

// schema.prisma and SQL migrations are outside the TypeScript program; `loadwise perf` adds their
// index findings after the source scan, and so does this.
function schemaFileFindings(root: string) {
  return [...checkRedundantSchemaIndexes(root, { dialect: projectDialect(root) }), ...checkPrismaSchemaFile(root)];
}

// Migration findings name their file relative to the project; fixes are built and applied from
// absolute paths.
async function migrationFindings(root: string) {
  const findings = await checkProjectMigrations({ root });
  return findings.map((finding) => ({ ...finding, file: path.resolve(root, finding.file) }));
}

// Markup template findings name their file relative to cwd; resolve to absolute paths like source
// findings so fixes load and apply inside the temp project root.
function markupFindings(root: string, files: FileMap) {
  const explicitFiles = Object.keys(files)
    .filter(isMarkupFile)
    .map((name) => path.join(root, name));
  if (!explicitFiles.length) return [];
  return scanMarkupFiles({ roots: [], explicitFiles }).findings.map((finding) => ({
    ...finding,
    file: finding.file ? path.resolve(process.cwd(), finding.file) : finding.file,
  }));
}

interface SourceScanRequest {
  root: string;
  files: FileMap;
  policy?: PerformancePolicy;
  migrations?: boolean;
}

async function scanSourceFiles({ root, files, policy, migrations }: SourceScanRequest) {
  const sources = Object.keys(files)
    .filter(isScannedSource)
    .map((name) => path.join(root, name));
  const findings: Finding[] = sources.length
    ? analyzeSources({ files: sources, policy, analyzers: sourceAnalyzers }).findings
    : [];
  findings.push(...markupFindings(root, files));
  findings.push(...schemaFileFindings(root));
  if (migrations) findings.push(...(await migrationFindings(root)));
  attachPerformanceFixes(findings, { comments: false });
  return findings;
}

async function scanProject(request: VerifyFixRequest & { root: string }) {
  const { root } = request;
  if (request.pillar === 'maintainability') {
    const { findings } = await scanMaintainability(root, request.policy ?? maintainabilityPolicy, {
      parallelFrom: Infinity,
    });
    attachMaintainabilityFixes(findings, root, { comments: false });
    return findings;
  }
  return scanSourceFiles({ root, files: request.files, policy: request.policy, migrations: request.migrations });
}

// Every file under the folder outside node_modules.
function walkFiles(folder: string): string[] {
  return fs.readdirSync(folder, { withFileTypes: true }).flatMap((entry) => {
    if (entry.name === 'node_modules') return [];
    const full = path.join(folder, entry.name);
    return entry.isDirectory() ? walkFiles(full) : [full];
  });
}

function diagnosticKeys(root: string) {
  const names = walkFiles(root).filter((file) => sourcePattern.test(path.basename(file)));
  const program = ts.createProgram(names, {
    strict: true,
    noEmit: true,
    // JavaScript samples are only checked for syntax errors.
    allowJs: true,
    checkJs: false,
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
    experimentalDecorators: true,
    skipLibCheck: true,
    types: [],
    lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'],
  });
  return ts.getPreEmitDiagnostics(program).map((diagnostic) => {
    const file = diagnostic.file ? path.relative(root, diagnostic.file.fileName) : '';
    return `${file} TS${diagnostic.code} ${ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ')}`;
  });
}

// A sample reported only as a contextual note is counted with its notes; otherwise a finding that
// stays only as a note after the fix counts as removed, because the CLI no longer shows it by
// default.
function reportedCount(findings: Finding[], ruleId: string, { includeContextual }: { includeContextual: boolean }) {
  return findings.filter(
    (finding: Finding) => finding.ruleId === ruleId && (includeContextual || !finding.contextualReason),
  ).length;
}

function createFileAccess(resolve: (file: string) => string): FileAccessors {
  return {
    readFile: (file: string) => fs.readFileSync(resolve(file), 'utf8'),
    writeFile: (file: string, text: string) => {
      fs.mkdirSync(path.dirname(resolve(file)), { recursive: true });
      fs.writeFileSync(resolve(file), text);
    },
  };
}

// Maintainability fixes that create a module are written together with their consumers, as
// `loadwise maint --fix` does.
function applyMaintainabilityFinding(root: string, finding: FixableFinding) {
  if (finding.fix.changes.some((change: FixChange) => change.create)) {
    const { refused } = applyBulkFixes([finding], root, { includeReview: true, selectedById: true });
    return { error: refused[0]?.reason };
  }
  return applyMaintainabilityFix(
    finding.fix,
    createFileAccess((file) => path.resolve(root, file)),
  );
}

function applyFinding(pillar: VerifyFixRequest['pillar'], root: string, finding: FixableFinding) {
  const result =
    pillar === 'maintainability'
      ? applyMaintainabilityFinding(root, finding)
      : applyFix(
          finding.fix,
          createFileAccess((file) => path.resolve(file)),
        );
  assert.equal(result.error, undefined, 'the fix should apply to the scanned text');
}

// `pillar` is 'security', 'performance', 'reliability', 'accessibility' or 'maintainability'; `files` maps relative names to
// contents (package stubs under node_modules included); `policy` is the optional query or
// maintainability policy. `migrations: true` also runs the migration checks of `loadwise perf
// migrations`, for samples whose finding is in a migration file. Schema and SQL files have no type
// check: the rescan is their only check, and it reports SQL it cannot parse.
async function verifyFix(request: VerifyFixRequest) {
  const { pillar, ruleId, files } = request;
  const root = createTempDirectory('loadwise-fix-verification-');
  let rescanRoot: string | undefined;
  try {
    writeProject(root, files);
    const findingsBefore = await scanProject({ ...request, root });
    const reported = findingsBefore.filter((finding) => finding.ruleId === ruleId);
    assert.ok(reported.length > 0, `${ruleId} should be reported for the sample`);
    const fixable = reported.find(hasFix);
    assert.ok(fixable, `${ruleId} should come with an automatic fix`);
    const diagnosticsBefore = countBy(diagnosticKeys(root), (key) => key);
    applyFinding(pillar, root, fixable);
    const newDiagnostics = newEntries(
      countBy(diagnosticKeys(root), (key) => key),
      diagnosticsBefore,
    );
    assert.deepEqual(newDiagnostics, [], `the fixed ${ruleId} code has new type errors`);
    // A new path keeps the rescan from reusing the schema and migration caches of the original project.
    rescanRoot = createTempDirectory('loadwise-fix-verification-rescan-');
    fs.cpSync(root, rescanRoot, { recursive: true });
    const findingsAfter = await scanProject({
      ...request,
      root: rescanRoot,
      files: { ...files, ...changedSources(root, files) },
    });
    const rulesBefore = countBy(findingsBefore, (finding: Finding) => finding.ruleId);
    const rulesAfter = countBy(findingsAfter, (finding: Finding) => finding.ruleId);
    const includeContextual = reportedCount(findingsBefore, ruleId, { includeContextual: false }) === 0;
    const countBefore = reportedCount(findingsBefore, ruleId, { includeContextual });
    const countAfter = reportedCount(findingsAfter, ruleId, { includeContextual });
    assert.ok(
      countAfter < countBefore,
      `${ruleId} is still reported after its fix (${countBefore} before, ${countAfter} after)`,
    );
    assert.deepEqual(newEntries(rulesAfter, rulesBefore), [], `the fix of ${ruleId} introduced other findings`);
  } finally {
    removeTempDirectory(root);
    if (rescanRoot) removeTempDirectory(rescanRoot);
  }
}

// Files a fix created are scanned on the rescan too; the sample's own files are read back from
// disk.
function changedSources(root: string, files: FileMap) {
  const created: FileMap = {};
  for (const file of walkFiles(root)) {
    const name = path.relative(root, file).split(path.sep).join('/');
    if (!(name in files) && name !== ambientFile) created[name] = '';
  }
  return created;
}

export { verifyFix };
