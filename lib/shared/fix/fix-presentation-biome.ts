import { spawnSync } from 'node:child_process';
import { existsSync, realpathSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { isRecord } from '../system/is-record.js';
import { childEnvironment } from '../system/child-environment.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import type { FileFormatResult, FormatFile, LineHunk } from '../types/fix-presentation.js';
import { lineHunks, splitRows } from './fix-presentation-rows.js';
import { introducedSyntaxError } from './fix-safety.js';

const biomeConfigNames = ['biome.json', 'biome.jsonc'];
const fileProbeTimeout = 5_000;
const formatterBuffer = 16 * 1024 * 1024;

interface BiomeProject {
  cwd: string;
  binary: string;
  root: string;
}

function projectBiome(folder: string, root: string): BiomeProject | undefined {
  try {
    folder = realpathSync.native(folder);
    root = realpathSync.native(root);
  } catch {
    // A proposed new file can be in a directory that does not exist yet.
    return;
  }
  if (!isPathInsideOrEqual(root, folder)) return;
  let binary: string | undefined;
  let configDirectory: string | undefined;
  for (let directory = folder; ; directory = path.dirname(directory)) {
    // Installation proximity chooses the tool. A config may be above or below that installation.
    if (!binary) {
      if (existsSync(path.join(directory, 'node_modules', 'prettier', 'package.json'))) return;
      const candidate = path.join(directory, 'node_modules', '@biomejs', 'biome', 'bin', 'biome');
      if (existsSync(candidate)) binary = candidate;
    }
    if (!configDirectory && biomeConfigNames.some((name) => existsSync(path.join(directory, name))))
      configDirectory = directory;
    if (configDirectory && binary) return { cwd: configDirectory, binary, root };
    if (!path.relative(root, directory) || path.dirname(directory) === directory) return;
  }
}

function acceptsFile(output: string, status: number | null): boolean {
  if (status !== 0 && status !== 1) return false;
  const result: unknown = JSON.parse(output);
  if (!isRecord(result) || result.command !== 'format' || !isRecord(result.summary)) return false;
  const { changed, unchanged, skipped } = result.summary;
  if (typeof changed !== 'number' || typeof unchanged !== 'number' || changed + unchanged !== 1 || skipped !== 0)
    return false;
  return (
    Array.isArray(result.diagnostics) &&
    result.diagnostics.every((diagnostic: unknown) => isRecord(diagnostic) && diagnostic.category === 'format')
  );
}

function ownedRowDeltas(ranges: FormatFile['ranges'], changes: readonly LineHunk[]): number[] | undefined {
  const deltas = ranges.map(() => 0);
  let index = 0;
  for (const { start, end, rows } of changes) {
    const insertion = start === end;
    while (index < ranges.length && (ranges[index].end < start || (!insertion && ranges[index].end === start))) index++;
    const range = ranges[index];
    if (!range || range.start > start || range.end < end) return;
    // An insertion on a shared edge has no unique owner.
    if (insertion && ranges[index + 1]?.start === start) return;
    deltas[index] += rows.length - (end - start);
  }
  return deltas;
}

function platformBinary(): string {
  let suffix = '';
  if (process.platform === 'linux') {
    const report = process.report.getReport();
    if (isRecord(report) && isRecord(report.header) && !report.header.glibcVersionRuntime) suffix = '-musl';
  }
  const executable = process.platform === 'win32' ? 'biome.exe' : 'biome';
  return `@biomejs/cli-${process.platform}-${process.arch}${suffix}/${executable}`;
}

let platformPackage: string | undefined;

function formatBiome(
  { binary, cwd, root }: BiomeProject,
  { file, text, ranges }: FormatFile,
  deadline: number,
): FileFormatResult {
  const unchanged = { file, steps: [text] };
  if (performance.now() >= deadline || process.env.BIOME_BINARY || !existsSync(file)) return unchanged;
  try {
    // The package's JS launcher spawns the native CLI. Supervise the actual formatter directly.
    const projectRoot = realpathSync.native(root);
    const physicalFile = realpathSync.native(file);
    if (!isPathInsideOrEqual(projectRoot, physicalFile)) return unchanged;
    const relative = path.relative(cwd, physicalFile);
    const launcher = realpathSync(binary);
    if (!isPathInsideOrEqual(projectRoot, launcher)) return unchanged;
    const executable = realpathSync(createRequire(launcher).resolve((platformPackage ??= platformBinary())));
    if (!isPathInsideOrEqual(projectRoot, executable)) return unchanged;
    const run = (args: string[], input?: string) => {
      const remaining = Math.ceil(deadline - performance.now());
      if (remaining <= 0) return;
      return spawnSync(executable, ['format', ...args], {
        cwd,
        input,
        env: childEnvironment(),
        encoding: 'utf8',
        windowsHide: true,
        timeout: Math.min(fileProbeTimeout, remaining),
        killSignal: 'SIGKILL',
        maxBuffer: formatterBuffer,
      });
    };
    // Biome ignores files.includes and VCS ignores on stdin. Ask it about the real path first.
    const probe = run(['--reporter=json', '--no-errors-on-unmatched', '--', relative]);
    if (!probe || !acceptsFile(probe.stdout, probe.status)) return unchanged;
    const candidate = run([`--stdin-file-path=${relative}`], text);
    if (!candidate || candidate.status !== 0 || !candidate.stdout || candidate.stdout === text) return unchanged;
    const changes = lineHunks(splitRows(text), splitRows(candidate.stdout));
    const rowDeltas = changes && ownedRowDeltas(ranges, changes);
    if (!rowDeltas || introducedSyntaxError(file, text, candidate.stdout)) return unchanged;
    return { file, steps: [candidate.stdout], rowDeltas };
  } catch {
    // Unknown reporter formats or binaries that could not run leave the fix as written.
    return unchanged;
  }
}

export { formatBiome, projectBiome };
