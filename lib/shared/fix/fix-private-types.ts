// The `verified-private-types` recipe of `loadwise fix`: makes locally used type declarations private once the
// application's own type and declaration check passes with the edits, which the Go engine runs in memory.
import fs from 'node:fs';
import path from 'node:path';
import { fileKey } from '../system/file-key.js';
import { parseJsonFile } from '../system/read-json.js';
import { syntaxOperation, type FileText, type SyntaxOutput } from '../system/syntax-engine.js';
import type { Finding, FixChange } from '../types.js';
import { startTypeCheckRun } from './fix-typecheck.js';

const recipe = 'verified-private-types';
// One baseline plus at most three batch trials. An unrecognised diagnostic withholds the batch.
const maxTrials = 3;
const entryFields = ['workspaces', 'main', 'module', 'browser', 'bin', 'exports', 'types', 'typings', 'typesVersions'];

// A manifest that is missing or malformed means the project cannot be verified, not that the scan
// should crash.
interface PackageManifest {
  private?: unknown;
  [field: string]: unknown;
}

interface PrivateTypeCandidate {
  finding: Finding;
  file: string;
  index: number;
  after: string;
  change: FixChange;
}

function readManifest(file: string): PackageManifest | undefined {
  try {
    return parseJsonFile<PackageManifest>(file);
  } catch {
    return undefined;
  }
}

/** The application's type check: the config that runs it and the engine's memory of the run. */
interface ApplicationCheck {
  config: string;
  run: string;
}

type ProjectErrors = SyntaxOutput<'projectErrors'>;

// The config that type-checks a private application nobody imports from: not a workspace, not a published package.
function applicationConfig(directory: string): string | undefined {
  if (
    ['pnpm-workspace.yaml', 'pnpm-workspace.yml', 'lerna.json'].some((file) =>
      fs.existsSync(path.join(directory, file)),
    )
  )
    return;
  const application = readManifest(path.join(directory, 'package.json'));
  if (!application) return;
  if (application.private !== true || entryFields.some((field) => field in application)) return;
  return ['tsconfig.typecheck.json', 'tsconfig.json']
    .map((name) => path.join(directory, name))
    .find((filePath) => fs.existsSync(filePath));
}

function inspectCandidate(
  finding: Finding,
  directory: string,
  rootFiles: ReadonlySet<string>,
  sources: Map<string, string[]>,
): PrivateTypeCandidate | undefined {
  if (finding.file === undefined || finding.line === undefined) return;
  const absolute = path.resolve(directory, finding.file);
  let realDirectory: string;
  let realAbsolute: string;
  try {
    realDirectory = fs.realpathSync(directory);
    realAbsolute = fs.realpathSync(absolute);
  } catch {
    return;
  }
  const relative = path.relative(realDirectory, realAbsolute);
  const file = fileKey(absolute);
  if (
    !relative ||
    relative === '..' ||
    path.isAbsolute(relative) ||
    relative.startsWith('..' + path.sep) ||
    !rootFiles.has(file)
  )
    return;
  if (!sources.has(file)) sources.set(file, fs.readFileSync(absolute, 'utf8').split('\n'));
  const index = finding.line - 1;
  const before = sources.get(file)?.[index]?.replace(/\r$/, '');
  if (before === undefined) return;
  const declaration = /^(\s*)export (?:type|interface) ([$\w]+)/.exec(before);
  if (!declaration || declaration[2] !== finding.exportName) return;
  const after = before.replace(/^(\s*)export /, '$1');
  return { finding, file, index, after, change: { file: finding.file, line: finding.line, before, after } };
}

// The errors of the application's check with the candidates' edits applied. The engine also checks the declarations
// the application would emit, where a private type an exported signature still names is an error.
function diagnose(
  { config, run }: ApplicationCheck,
  candidates: readonly PrivateTypeCandidate[],
  sources: ReadonlyMap<string, string[]>,
): ProjectErrors {
  const lines = new Map<string, string[]>();
  for (const { file, index, after } of candidates) {
    let fileLines = lines.get(file);
    if (!fileLines) {
      fileLines = [...(sources.get(file) ?? [])];
      lines.set(file, fileLines);
    }
    const original = fileLines[index];
    fileLines[index] = after + (original.endsWith('\r') ? '\r' : '');
  }
  const overrides: FileText[] = Array.from(lines, ([file, content]) => ({ file, text: content.join('\n') }));
  return syntaxOperation('projectErrors', { config, overrides, run });
}

function attachVerifiedPrivateTypes(findings: Finding[], directory: string) {
  const proposed = findings.filter(
    (finding: Finding) => finding.suggestedRecipe === recipe && !finding.fix && !finding.contextualReason,
  );
  if (!proposed.length) return findings;
  const config = applicationConfig(directory);
  const check = config ? { config, run: startTypeCheckRun() } : undefined;
  const sources = new Map<string, string[]>();
  const baseline = check && diagnose(check, [], sources);
  if (!check || !baseline?.roots) {
    console.error(
      'Private type verification requires a private single application with a readable TypeScript configuration.',
    );
    return findings;
  }
  const roots = new Set(baseline.roots.map(fileKey));
  let candidates = proposed
    .map((finding: Finding) => inspectCandidate(finding, directory, roots, sources))
    .filter((candidate): candidate is PrivateTypeCandidate => candidate !== undefined);
  if (!candidates.length) return findings;
  const [baselineError] = baseline.errors;
  if (baselineError) {
    console.error(
      `Private type verification skipped: baseline TypeScript check returned TS${baselineError.code}. ${baselineError.message}`,
    );
    return findings;
  }
  for (let trial = 0; trial < maxTrials && candidates.length; trial++) {
    const { errors } = diagnose(check, candidates, sources);
    if (!errors.length) {
      for (const { finding, change } of candidates) {
        finding.fix = {
          requiresReview: true,
          safety: 'unsafe',
          changes: [change],
          note: 'This batch passed the application’s TypeScript and declaration checks in memory. Confirm external users do not import the type before removing its export.',
        };
        finding.fixable = true;
      }
      break;
    }
    const messages = errors.map(({ message }) => message);
    const remaining = candidates.filter(
      ({ finding }) => !messages.some((message) => message.includes("'" + finding.exportName + "'")),
    );
    if (remaining.length === candidates.length) break;
    candidates = remaining;
  }
  return findings;
}

export { attachVerifiedPrivateTypes };
