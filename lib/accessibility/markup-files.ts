// The markup files outside the TypeScript program: .html, .htm, .vue, .svelte and .astro. They are listed under the scanned
// folders with the same exclusions the source pass uses (ignored and build folders, minified and vendored files, the
// config's "ignore" paths, --staged and --changed-since), then read one by one.
import path from 'node:path';
import { isVendoredMinified } from '../shared/analysis/execution-context.js';
import { readComponentSource } from '../shared/system/component-source.js';
import { readHtmlSource } from '../shared/system/html-source.js';
import { recordSkippedFile } from '../shared/reporting/coverage-notes.js';
import type { Finding, ScanResult, SkippedFile } from '../shared/types.js';
import { isMarkupFile, listFrontendCandidateFiles } from '../shared/frontend-detect.js';
import { jinjaHtmlFile } from '../shared/frontend-detect.js';
import { analyzeTemplateFile, withTemplateUrlCache } from './template-file.js';
import { relativePosix } from '../shared/system/posix-path.js';

interface MarkupScanInput {
  /** The folders to list markup files in; empty when files are named explicitly. */
  roots: readonly string[];
  /** Markup files named on the command line, read whether or not a scope or ignore rule would list them. */
  explicitFiles: readonly string[];
  /** Whether a listed file is scanned: the config's ignore paths and the changed files. */
  isScanned?: (absoluteFile: string) => boolean;
  acceptsFile?: (absoluteFile: string) => boolean;
  analyze?: typeof analyzeTemplateFile;
  checker?: string;
}

function listedMarkupFiles(
  root: string,
  { isScanned, acceptsFile = isMarkupFile, checker = 'accessibility' }: MarkupScanInput,
  skippedFiles: SkippedFile[],
): string[] {
  let files: readonly string[];
  try {
    const inventory = listFrontendCandidateFiles(root);
    files = inventory.files;
    for (const { file, reason } of inventory.skippedFiles) {
      skippedFiles.push({ file: relativePosix(process.cwd(), file), reason });
    }
  } catch (error) {
    const file = relativePosix(process.cwd(), root) || '.';
    const reason = `Could not list markup files: ${error instanceof Error ? error.message : String(error)}`;
    recordSkippedFile(skippedFiles, { file, reason }, `The ${checker} analysis of ${file} was incomplete (${reason}).`);
    return [];
  }
  return files
    .filter((file) => !isVendoredMinified(file))
    .map((file) => path.resolve(root, file))
    .filter((absolute) => acceptsFile(absolute) && (isScanned?.(absolute) ?? true));
}

/** The findings of one markup file; a file that cannot be read or analyzed is recorded as skipped instead. */
function findingsOfFile(
  absolute: string,
  skippedFiles: SkippedFile[],
  analyze: typeof analyzeTemplateFile,
  checker: string,
): Finding[] {
  const file = relativePosix(process.cwd(), absolute);
  try {
    // The absolute path lets Angular .html templates find their component's sibling .ts file; findings report the path
    // relative to the working directory, as program findings do.
    const extension = path.extname(absolute).toLowerCase();
    const framework =
      extension === '.astro'
        ? 'Astro'
        : extension === '.vue'
          ? 'Vue'
          : extension === '.svelte'
            ? 'Svelte'
            : jinjaHtmlFile.test(absolute)
              ? 'Jinja'
              : undefined;
    const source = framework ? readComponentSource(absolute, framework) : readHtmlSource(absolute);
    const result = analyze(absolute, source);
    if (result.skipReason) {
      recordSkippedFile(
        skippedFiles,
        { file, reason: result.skipReason },
        `The ${checker} analysis of ${file} was skipped (${result.skipReason}).`,
      );
      return [];
    }
    return result.findings.map((finding) => ({ ...finding, file }));
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    recordSkippedFile(
      skippedFiles,
      { file, reason: message },
      `The ${checker} analysis of ${file} failed (${message}). Skipped that file.`,
    );
    return [];
  }
}

function planMarkupFiles(input: MarkupScanInput) {
  const inventorySkips: SkippedFile[] = [];
  const files = new Set([
    ...input.explicitFiles.map((file) => path.resolve(file)),
    ...input.roots.flatMap((root) => listedMarkupFiles(root, input, inventorySkips)),
  ]);
  return { files, inventorySkips };
}

/** The accessibility findings of every markup file the input selects, and how many files were read. */
function scanMarkupFiles(input: MarkupScanInput): ScanResult {
  const { files, inventorySkips } = planMarkupFiles(input);
  const fileSkips: SkippedFile[] = [];
  const findings = withTemplateUrlCache(() =>
    [...files].flatMap((file) =>
      findingsOfFile(file, fileSkips, input.analyze ?? analyzeTemplateFile, input.checker ?? 'accessibility'),
    ),
  );
  const skippedFiles = [...inventorySkips, ...fileSkips];
  return { scannedFiles: files.size - fileSkips.length, findings, ...(skippedFiles.length && { skippedFiles }) };
}

export { isMarkupFile, planMarkupFiles, scanMarkupFiles };
export type { MarkupScanInput };
