import fs from 'node:fs';
import path from 'node:path';
import { isMarkupFile, scanMarkupFiles } from '../../accessibility/markup-files.js';
import { scanMarkupInGo } from '../../accessibility/engine-markup.js';
import { goEngineSelected } from '../engine/go-engine.js';
import { isPerfMarkupFile } from '../../accessibility/frontend-detect.js';
import type { ScanResult } from '../../shared/types.js';
import { scanEditorMarkup, scanPerfMarkup } from '../frontend/perf-markup.js';
import type { ChangedScope } from '../types/source-scan-values.js';
import type { SourceCommand } from '../types/source-command.js';
import { scanFilter } from './cli-output.js';
import type { PerformanceScanResult, ScanValues, WorkspaceTarget } from './cli-types.js';

interface MarkupScanInput {
  values: ScanValues;
  workspace: WorkspaceTarget | undefined;
  scope: ChangedScope | undefined;
  markupFiles: readonly string[];
  /** Whether TypeScript files were named on the command line, which limits the scan to them. */
  hasNamedSources: boolean;
}

// Markup files sit outside the TypeScript program, so their findings come from reading the selected files. Markup
// files named on the command line are the only ones read; otherwise every one under the scanned folders is.
function partitionMarkupInputs(namedFiles: readonly string[], commands: readonly SourceCommand[]) {
  const markupFilter = commands.includes('a11y')
    ? isMarkupFile
    : commands.includes('perf')
      ? isPerfMarkupFile
      : undefined;
  const markupFiles = markupFilter ? namedFiles.filter(markupFilter) : [];
  return {
    markupFiles,
    positionals: namedFiles.filter((file) => !markupFiles.includes(file)),
    supportsMarkup: markupFilter !== undefined,
  };
}

function markupScan(
  { values, workspace, scope, markupFiles, hasNamedSources }: MarkupScanInput,
  mode: 'a11y' | 'perf' | 'editor',
): ScanResult {
  const explicitFiles = mode === 'perf' ? markupFiles.filter(isPerfMarkupFile) : markupFiles;
  if ((hasNamedSources || markupFiles.length) && !explicitFiles.length) return { scannedFiles: 0, findings: [] };
  const project = path.resolve(values.project ?? '.');
  const root = fs.statSync(project).isDirectory() ? project : path.dirname(project);
  const roots =
    workspace && values.workspace.length ? workspace.packages.map(({ directory }) => path.resolve(directory)) : [root];
  const input = {
    roots: explicitFiles.length ? [] : roots,
    explicitFiles,
    isScanned: scanFilter(values.settings, scope),
    ...(mode === 'perf' && { acceptsFile: isPerfMarkupFile, analyze: scanPerfMarkup, checker: 'performance' }),
    ...(mode === 'editor' && { analyze: scanEditorMarkup, checker: 'accessibility and performance' }),
  };
  return goEngineSelected() ? scanMarkupInGo(input, mode) : scanMarkupFiles(input);
}

function appendMarkupFindings(result: PerformanceScanResult, markup: ScanResult): void {
  result.scannedFiles += markup.scannedFiles;
  for (const finding of markup.findings) result.findings.push(finding);
  if (markup.skippedFiles) result.skippedFiles = [...(result.skippedFiles ?? []), ...markup.skippedFiles];
}

function hasMarkupCoverage(markup: ScanResult | undefined): boolean {
  return Boolean(markup?.scannedFiles || markup?.skippedFiles?.length);
}

export { appendMarkupFindings, hasMarkupCoverage, isPerfMarkupFile, markupScan, partitionMarkupInputs };
