import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import type { CliJsonReport } from '../types/polyglot-report.js';

const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');

// Scans a fixture folder through the CLI. Every file of the folder is scanned, so a test writes only what it asserts on.
export function scanPolyglotFolder(root: string) {
  const { status, stdout, stderr } = spawnSync(
    process.execPath,
    [cli, 'maint', '.', '--json', '--include-contextual'],
    { cwd: root, encoding: 'utf8', windowsHide: true, maxBuffer: 64 * 1024 * 1024 },
  );
  assert.ok(status === 0 || status === 1 || status === 2, stderr);
  const report: CliJsonReport & { languageCounts?: Record<string, number> } = JSON.parse(stdout);
  const skipped = report.skippedFiles ?? [];
  return { findings: report.findings ?? [], languageCounts: report.languageCounts, skipped, stderr };
}
