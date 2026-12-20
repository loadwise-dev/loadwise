import { createRequire } from 'node:module';
import path from 'node:path';
import type { parse as parseAstro } from '@astrojs/compiler/sync';
import { restoreUndefinedKeys, runScanKind, type ParsedDocument } from '../performance/engine/go-engine.js';
import { readComponentSource } from '../shared/system/component-source.js';
import { isRecord } from '../shared/system/is-record.js';
import { toPosixPath } from '../shared/system/posix-path.js';
import type { ScanResult } from '../shared/types.js';
import { planMarkupFiles, type MarkupScanInput } from './markup-files.js';

const require = createRequire(import.meta.url);

function astroDocument(source: string) {
  try {
    const { parse }: { parse: typeof parseAstro } = require('@astrojs/compiler/sync');
    const { ast, diagnostics } = parse(source, { position: true });
    return { ast, diagnostics };
  } catch {
    return null;
  }
}

function scanMarkupInGo(input: MarkupScanInput, mode: 'a11y' | 'perf' | 'editor'): ScanResult {
  const { files, inventorySkips } = planMarkupFiles(input);
  if (!files.size) {
    return { scannedFiles: 0, findings: [], ...(inventorySkips.length && { skippedFiles: inventorySkips }) };
  }
  const documents: ParsedDocument[] = [];
  const astroSources: Record<string, string> = {};
  const astroErrors: Record<string, string> = {};
  // Pass the exact text parsed by the compiler so a concurrent file change cannot invalidate its offsets.
  const paths: string[] = [];
  for (const absolute of files) {
    const file = toPosixPath(absolute);
    paths.push(file);
    if (path.extname(file).toLowerCase() !== '.astro') continue;
    try {
      astroSources[file] = readComponentSource(absolute, 'Astro');
    } catch (error) {
      astroErrors[file] = error instanceof Error ? error.message : String(error);
      continue;
    }
    documents.push({ kind: 'astro', file, document: astroDocument(astroSources[file]) });
  }
  const payload = { mode, files: paths, astroSources, astroErrors };
  const { result, notes } = runScanKind<ScanResult>('markup', payload, { documents });
  for (const finding of result.findings) {
    restoreUndefinedKeys(finding);
    // Markup findings use a relative POSIX path, but the related elements retain the native absolute name.
    if (!Array.isArray(finding.related)) continue;
    for (const location of finding.related) {
      if (isRecord(location) && typeof location.file === 'string') location.file = path.normalize(location.file);
    }
  }
  for (const note of notes) console.error(note);
  if (inventorySkips.length) result.skippedFiles = [...inventorySkips, ...(result.skippedFiles ?? [])];
  return result;
}

export { scanMarkupInGo };
