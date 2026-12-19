// The swallowed-error rule only reads syntax, so it can also check the project's source files that no
// TypeScript program analyzed (plain JavaScript without `allowJs`, scripts outside `include`)
// without building a second program. The scan runs this once, after every program has run.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { withSyntax } from '../shared/analysis/compiler.js';
import { relativeToProject, reviewedReason, reviewMarkers } from '../performance/analysis/review-context.js';
import { listFiles } from '../shared/system/project-files.js';
import { fileKey } from '../shared/system/file-key.js';
import { isGeneratedPath, isVendoredMinified } from '../shared/analysis/execution-context.js';
import { isPathInsideOrEqual } from '../shared/system/path-inside.js';
import { checkSwallowedErrors, swallowedErrorApplies } from './swallowed-errors.js';
import { recordUnparsedFile, unparsedFileNote } from '../shared/reporting/flow-skips.js';
import { checkStandaloneInGoEngine, plannedScanEngine, type StandaloneCheck } from '../performance/engine/go-engine.js';
import { recordSkippedFile } from '../shared/reporting/coverage-notes.js';
import { errorCode } from '../shared/system/error-code.js';
import { readBoundedSourceBytes } from '../shared/system/component-source.js';
import { compactInlineImages } from './standalone-images.js';
import {
  locateDiagnostic,
  remainingSyntaxFailures,
  syntaxFailureMessage,
} from '../shared/analysis/valid-javascript.js';
import type { Finding, ScanResult, SkippedFile } from '../shared/types.js';
import { normalizeSlashes, relativePosix } from '../shared/system/posix-path.js';

const implementationFile = /(?<!\.d)\.[cm]?[jt]sx?$/i;

function standaloneKey(file: string): string {
  const key = fileKey(file);
  return bundled.sys.useCaseSensitiveFileNames ? key : key.toLowerCase();
}

// Scripts and bundles can sit in folders with no tsconfig of their own, so the repository is the
// unit, not the config folder.
function repositoryRoot(configFolder: string): string {
  for (let folder = configFolder; ; folder = path.dirname(folder)) {
    if (fs.existsSync(path.join(folder, '.git'))) return folder;
    if (path.dirname(folder) === folder) return configFolder;
  }
}

// The shallowest folders that hold the given files.
function holdingFolders(files: readonly string[]): string[] {
  const folders = [...new Set(files.map((file) => path.dirname(path.resolve(file))))].sort(
    (left, right) => left.length - right.length,
  );
  // Check path ancestors instead of comparing every pair of sibling directories.
  const kept = new Set<string>();
  return folders.filter((folder) => {
    const key = standaloneKey(folder);
    let current = key;
    while (!kept.has(current)) {
      const parent = path.dirname(current);
      if (parent === current) {
        kept.add(key);
        return true;
      }
      current = parent;
    }
    return false;
  });
}

interface VisitedConfig {
  config: string;
  scope?: string;
  // A config file named on the command line.
  explicit?: boolean;
  fileNames: readonly string[];
}

// The folders to sweep for one visited config. A folder input sweeps that folder. A config named on
// the command line lists exactly what it checks, so only the folders holding its sources are swept.
// An unfiltered monorepo sweeps the repository, including scripts between the packages.
function sweptFolders({ config, scope, explicit, fileNames }: VisitedConfig): string[] {
  if (explicit) {
    return holdingFolders(
      fileNames.filter((file) => implementationFile.test(file) && (!scope || isPathInsideOrEqual(scope, file))),
    );
  }
  return [scope ?? repositoryRoot(path.dirname(path.resolve(config)))];
}

function checkStandaloneFile(absolute: string, skippedFiles: SkippedFile[]): Finding[] {
  let text: string;
  try {
    text = readBoundedSourceBytes(absolute, 'Standalone', compactInlineImages).toString('utf8');
  } catch (error) {
    const file = relativePosix(process.cwd(), absolute);
    const code = errorCode(error);
    const reason =
      error instanceof RangeError ? error.message : 'Could not read standalone source' + (code ? ` (${code})` : '');
    recordSkippedFile(skippedFiles, { file, reason }, `${file}: ${reason}. Skipped that file.`);
    return [];
  }
  const sourceFile = bundled.createSourceFile(absolute, text, bundled.ScriptTarget.Latest, true);
  const relative = normalizeSlashes(relativeToProject(absolute));
  const diagnostics = remainingSyntaxFailures(
    absolute,
    sourceFile.parseDiagnostics ?? [],
    locateDiagnostic,
    sourceFile.text,
  );
  if (diagnostics.length) {
    if (!withSyntax(bundled, () => swallowedErrorApplies(sourceFile, relative))) return [];
    const file = relativePosix(process.cwd(), absolute);
    const positionOf = (start = 0) => sourceFile.getLineAndCharacterOfPosition(start);
    const failures = diagnostics.map(({ code, start }) => ({ code, line: positionOf(start).line }));
    recordUnparsedFile(skippedFiles, absolute, failures, (index) => {
      const diagnostic = diagnostics[index];
      const { line, character } = positionOf(diagnostic.start);
      const message = syntaxFailureMessage(sourceFile, diagnostic);
      const reason = `${file}(${line + 1},${character + 1}) ${message}`;
      return { skipped: { file, reason }, note: `${reason} Skipped that file, which does not parse.` };
    });
    return [];
  }
  const findings = withSyntax(bundled, () => checkSwallowedErrors(sourceFile, relative));
  const hasReviewComments = reviewMarkers.some((marker) => sourceFile.text.includes(marker));
  return findings.map((finding) => {
    const reason = hasReviewComments ? reviewedReason(sourceFile, (finding.line ?? 1) - 1, finding.ruleId) : undefined;
    return { ...finding, file: absolute, ...(reason && { contextualReason: reason }) };
  });
}

/** What checkStandaloneFile returns and records for a file the Go engine checked. */
function engineFindings(absolute: string, check: StandaloneCheck, skippedFiles: SkippedFile[]): Finding[] {
  // The engine leaves a source it cannot read as this module reads it (unreadable, over the size limit) to this module.
  if (check.deferred) return checkStandaloneFile(absolute, skippedFiles);
  const { unparsed } = check;
  if (unparsed) {
    const file = relativePosix(process.cwd(), absolute);
    recordUnparsedFile(skippedFiles, absolute, unparsed.failures, (index) =>
      unparsedFileNote(file, unparsed.reasons[index]),
    );
    return [];
  }
  for (const finding of check.findings) finding.file = absolute;
  return check.findings;
}

type StandaloneCoverage = NonNullable<ScanResult['standaloneCoverage']>;

export interface StandaloneOptions {
  roots: Iterable<string>;
  filesIn?: (directory: string) => readonly string[];
  isScanned: (file: string) => boolean;
  skippedFiles: SkippedFile[];
  excludedFiles?: readonly string[];
  coverage?: StandaloneCoverage;
  onlyFiles?: (filename: string) => boolean;
}

export function countsWithStandalone(
  scannedFiles: number,
  standaloneCoverage: StandaloneCoverage,
): Pick<ScanResult, 'scannedFiles' | 'standaloneCoverage'> {
  const { checked, skipped, excluded } = standaloneCoverage;
  return { scannedFiles: scannedFiles + checked, ...((checked || skipped || excluded) && { standaloneCoverage }) };
}

// `roots` are the folders to list; `isScanned` takes an absolute file name and says whether any
// program analyzed it. A file filter limits individual candidates, never the entire sweep.
function standaloneFindings({
  roots,
  filesIn = listFiles,
  isScanned,
  skippedFiles,
  excludedFiles = [],
  coverage = { checked: 0, skipped: 0, excluded: 0 },
  onlyFiles,
}: StandaloneOptions): Finding[] {
  const checked = new Set(excludedFiles.map((file) => standaloneKey(file)));
  for (const { file } of skippedFiles) checked.add(standaloneKey(file));
  const findings: Finding[] = [];
  const count = (found: (skippedFiles: SkippedFile[]) => Finding[]): void => {
    const previousSkips = skippedFiles.length;
    findings.push(...found(skippedFiles));
    if (skippedFiles.length === previousSkips) coverage.checked++;
    else coverage.skipped++;
  };
  // The Go engine checks the files in one call, once all of them are listed.
  const forEngine: string[] | undefined = plannedScanEngine() === 'go' ? [] : undefined;
  for (const root of roots) {
    for (const relative of filesIn(root)) {
      if (!implementationFile.test(relative)) continue;
      const absolute = path.resolve(root, relative);
      const key = standaloneKey(absolute);
      if (checked.has(key) || isScanned(absolute) || isVendoredMinified(absolute)) continue;
      checked.add(key);
      if ((onlyFiles && !onlyFiles(absolute)) || isGeneratedPath(relativeToProject(absolute))) {
        coverage.excluded++;
        continue;
      }
      if (forEngine) forEngine.push(absolute);
      else count((skipped) => checkStandaloneFile(absolute, skipped));
    }
  }
  if (forEngine?.length) {
    const results = checkStandaloneInGoEngine(forEngine);
    forEngine.forEach((absolute, index) => count((skipped) => engineFindings(absolute, results[index], skipped)));
  }
  return findings;
}

export { standaloneFindings, sweptFolders };
