import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import path from 'node:path';
import { bottomFirst, lineHunks, splitRows } from './fix-presentation-rows.js';
import { formatBiome, projectBiome } from './fix-presentation-biome.js';
import { diagnoseTexts, syntaxErrorCount } from './fix-safety.js';
import { syntaxOperation } from '../system/syntax-engine.js';
import { childEnvironment } from '../system/child-environment.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { isRecord } from '../system/is-record.js';
import { isTempRoot } from '../project-root.js';
import type {
  FileFormatResult,
  FormatFile,
  FormatOutput,
  FormatRequest,
  PrettierApi,
} from '../types/fix-presentation.js';

const missingPrettierNote =
  'For project formatting, install Prettier or configure a local Biome installation and set LOADWISE_ALLOW_BIOME=1.';
const scriptFile = /\.[cm]?[jt]sx?$/i;
// Generous: a run formats every changed range of every touched file in one process.
const formatTimeoutMs = 120_000;
const formatOutputLimit = 1 << 30;

// The folder the project's tools may live in: the enclosing Git repository, so a workspace member finds
// the Prettier installed at the repository root, or the scanned folder when it is not in a repository.
function projectBoundary(root: string): string {
  for (let directory = path.resolve(root); ; directory = path.dirname(directory)) {
    if (isTempRoot(directory)) return path.resolve(root);
    if (existsSync(path.join(directory, '.git'))) return directory;
    if (path.dirname(directory) === directory) return path.resolve(root);
  }
}

// A package or config may be a symlink, including one under a linked parent folder.
export function withinProject(boundary: string, file: string): boolean {
  const physicalBoundary = realpathSync.native(boundary);
  return (
    (isPathInsideOrEqual(boundary, file) || isPathInsideOrEqual(physicalBoundary, file)) &&
    isPathInsideOrEqual(physicalBoundary, realpathSync.native(file))
  );
}

// Prettier executes a JavaScript config, both when it formats and when it only inspects a file, so one
// above the project boundary would run code from outside the project; its lines are then left unformatted,
// since Prettier's defaults would give them a style that config may not use. A config this Prettier cannot
// locate is left out, formatting with the defaults.
type ConfigUse = 'project' | 'defaults' | 'skip';

// Prettier 3's config names, which include every name Prettier 2 reads. A manifest counts only with a `prettier` key.
const prettierConfigNames = [
  '.prettierrc',
  '.prettierrc.json',
  '.prettierrc.yml',
  '.prettierrc.yaml',
  '.prettierrc.json5',
  '.prettierrc.js',
  'prettier.config.js',
  '.prettierrc.ts',
  'prettier.config.ts',
  '.prettierrc.mjs',
  'prettier.config.mjs',
  '.prettierrc.mts',
  'prettier.config.mts',
  '.prettierrc.cjs',
  'prettier.config.cjs',
  '.prettierrc.cts',
  'prettier.config.cts',
  '.prettierrc.toml',
];
const yamlPrettierKey = /^["']?prettier["']?\s*:/m;
const firstLookupSafeMajor = 3;

function readText(file: string): string | undefined {
  try {
    return readFileSync(file, 'utf8');
  } catch {
    return undefined;
  }
}

function hasPrettierKey(manifest: string): boolean {
  const text = readText(manifest);
  if (text === undefined) return false;
  if (manifest.endsWith('.yaml')) return yamlPrettierKey.test(text);
  try {
    const parsed: unknown = JSON.parse(text);
    return isRecord(parsed) && 'prettier' in parsed;
  } catch {
    return false;
  }
}

// Every Prettier config from the file's folder up to the file system root, nearest first. Manifests are read as data.
function prettierConfigFiles(folder: string): string[] {
  const found: string[] = [];
  for (let directory = folder; ; directory = path.dirname(directory)) {
    const manifests = ['package.json', 'package.yaml'].map((name) => path.join(directory, name)).filter(hasPrettierKey);
    const configs = prettierConfigNames.map((name) => path.join(directory, name)).filter((file) => existsSync(file));
    found.push(...manifests, ...configs);
    if (path.dirname(directory) === directory) return found;
  }
}

// Prettier 2 locates a config with cosmiconfig, which loads (and so runs) each config it finds and passes over an
// empty one, so its lookup is never called and any config above the boundary skips the file.
function lookupLoadsConfigs(prettier: PrettierApi): boolean {
  const version: unknown = 'version' in prettier ? prettier.version : undefined;
  return typeof version !== 'string' || Number.parseInt(version, 10) < firstLookupSafeMajor;
}

// EditorConfig can merge multiple ancestors. Prettier offers no custom stop directory,
// so disable this part of the lookup if an outside file could be included.
function editorConfigWithinProject(file: string, boundary: string): boolean {
  for (let folder = path.dirname(file); ; folder = path.dirname(folder)) {
    const candidate = path.join(folder, '.editorconfig');
    if (existsSync(candidate) && !withinProject(boundary, candidate)) return false;
    if (folder === path.dirname(folder)) return true;
  }
}

async function projectConfigUse(prettier: PrettierApi, file: string, boundary: string): Promise<ConfigUse> {
  const locate: unknown = 'resolveConfigFile' in prettier ? prettier.resolveConfigFile : undefined;
  if (typeof locate !== 'function') return 'defaults';
  const configs = prettierConfigFiles(path.dirname(file));
  const outside = configs.filter((config) => !withinProject(boundary, config));
  if (outside.length && (configs[0] === outside[0] || lookupLoadsConfigs(prettier))) return 'skip';
  if (lookupLoadsConfigs(prettier)) return 'project';
  // Prettier 3 only checks that its config files exist, and may know names this list does not.
  const configFile: unknown = await locate.call(prettier, file);
  return typeof configFile !== 'string' || withinProject(boundary, configFile) ? 'project' : 'skip';
}

// Start each Biome invocation in this process so the Prettier worker's timeout cannot orphan it.
function formatRanges(
  entryFile: string,
  root: string,
  files: readonly FormatFile[],
): Map<string, FileFormatResult> | undefined {
  const scripts = files.filter(({ file, ranges }: FormatFile) => scriptFile.test(file) && ranges.length);
  if (!scripts.length) return new Map();
  const biomeDeadline = performance.now() + formatTimeoutMs;
  const results = new Map<string, FileFormatResult>();
  const prettierFiles: FormatFile[] = [];
  for (const input of scripts) {
    const biome = process.env.LOADWISE_ALLOW_BIOME === '1' && projectBiome(path.dirname(input.file), root);
    if (biome) results.set(input.file, formatBiome(biome, input, biomeDeadline));
    else prettierFiles.push(input);
  }
  if (!prettierFiles.length) return results;
  const child = spawnSync(process.execPath, [entryFile], {
    input: JSON.stringify({ root, files: prettierFiles }),
    env: childEnvironment(),
    encoding: 'utf8',
    maxBuffer: formatOutputLimit,
    timeout: formatTimeoutMs,
    killSignal: 'SIGKILL',
    windowsHide: true,
  });
  let output: FormatOutput;
  try {
    output = JSON.parse(child.stdout);
  } catch {
    console.error('Could not format applied fixes: ' + (child.error?.message ?? child.stderr.trim()));
    return results;
  }
  if (output.missing) {
    if (results.size) return results;
    console.error(missingPrettierNote);
    return;
  }
  for (const result of output.results ?? []) results.set(result.file, result);
  return results;
}

function rangeOffsets(
  text: string,
  [startRow, endRow]: readonly [number, number],
): { rangeStart: number; rangeEnd: number } {
  const starts = [0];
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1)) starts.push(index + 1);
  const rangeEnd = endRow < starts.length ? starts[endRow] - 1 : text.length;
  return { rangeStart: starts[Math.min(startRow, starts.length - 1)], rangeEnd };
}

// Prettier widens a range to whole statements or members, such as a method whose parameters
// changed. Only the line hunks that touch the changed rows `[start, end)` are kept, so the rest of
// that method stays byte-identical. Returns undefined when that cannot be done safely.
function keptFormatting(
  file: string,
  text: string,
  formatted: string,
  [start, end]: readonly [number, number],
): string | undefined {
  if (formatted === text) return text;
  const rows = splitRows(text);
  const hunks = lineHunks(rows, splitRows(formatted));
  if (!hunks) return;
  for (const hunk of hunks.reverse()) {
    const touches =
      hunk.start === hunk.end ? start <= hunk.start && hunk.start <= end : hunk.start < end && start < hunk.end;
    if (touches) rows.splice(hunk.start, hunk.end - hunk.start, ...hunk.rows);
  }
  const kept = rows.join('\n');
  if (kept === text) return kept;
  // Hunks taken apart could split one change Prettier made across them, such as a moved
  // parenthesis. A spliced `formatted` from formattedSiblings can carry the same split, so the
  // result is checked even when it is unchanged.
  diagnoseTexts([
    { file, text: kept },
    { file, text },
  ]);
  return syntaxErrorCount(file, kept) <= syntaxErrorCount(file, text) ? kept : undefined;
}

// Prettier can also reformat a whole block around the range, rewriting a neighbouring statement
// that shares no unchanged row with the changed ones. This keeps only the formatted siblings that
// overlap the range: the innermost node holding the range has the same children in both texts, so
// their whole lines are swapped one for one. Returns undefined when the two parses do not line up.
function formattedSiblings(
  file: string,
  text: string,
  formatted: string,
  range: { rangeStart: number; rangeEnd: number },
): string | undefined {
  return syntaxOperation('formatSiblings', { file, text, formatted, ...range }).text ?? undefined;
}

// Prettier 2 accepts only one ignore file. Keep the package's exclusions and
// also honor the enclosing workspace's, each relative to its own directory.
async function acceptsPrettierFile(
  prettier: PrettierApi,
  file: string,
  root: string,
  boundary: string,
  resolveConfig: boolean,
): Promise<boolean> {
  for (let directory = path.resolve(root); ; directory = path.dirname(directory)) {
    const ignorePath = path.join(directory, '.prettierignore');
    const exists = existsSync(ignorePath);
    if (exists && !withinProject(boundary, ignorePath)) return false;
    if (exists || directory === boundary) {
      const options = { ignorePath, resolveConfig };
      const info = await prettier.getFileInfo(file, options);
      if (info.ignored || !info.inferredParser) return false;
    }
    if (directory === boundary) return true;
  }
}

async function formatInChild(
  { root, files }: FormatRequest,
  { projectPrettier }: { projectPrettier: (folder: string, root: string) => PrettierApi | undefined },
): Promise<FormatOutput> {
  const prettierByFolder = new Map<string, PrettierApi | undefined>();
  const loadPrettier = (file: string): PrettierApi | undefined => {
    const folder = path.dirname(file);
    if (!prettierByFolder.has(folder)) {
      prettierByFolder.set(folder, projectPrettier(folder, root));
    }
    return prettierByFolder.get(folder);
  };
  const results: FileFormatResult[] = [];
  let loaded = false;
  for (const input of files) {
    const { file, text, ranges } = input;
    const prettier = loadPrettier(file);
    const steps: string[] = [];
    results.push({ file, steps });
    if (!prettier) continue;
    loaded = true;
    try {
      const boundary = projectBoundary(root);
      const configUse = await projectConfigUse(prettier, file, boundary);
      if (configUse === 'skip') continue;
      const useConfig = configUse === 'project';
      if (!(await acceptsPrettierFile(prettier, file, root, boundary, useConfig))) continue;
      const config = useConfig
        ? ((await prettier.resolveConfig(file, { editorconfig: editorConfigWithinProject(file, boundary) })) ?? {})
        : {};
      let current = text;
      for (const { start, end } of bottomFirst(ranges)) {
        const range = [start, end] as const;
        // `auto` keeps the file's own line endings on the rows Prettier leaves alone.
        const offsets = rangeOffsets(current, range);
        const formatted = await prettier.format(current, {
          ...config,
          filepath: file,
          ...offsets,
          endOfLine: 'auto',
        });
        const siblings = formatted === current ? formatted : formattedSiblings(file, current, formatted, offsets);
        current = keptFormatting(file, current, siblings ?? formatted, range) ?? current;
        steps.push(current);
      }
    } catch {
      // Text Prettier cannot handle keeps the ranges formatted so far and is otherwise left as written.
    }
  }
  return loaded || !files.length ? { results } : { missing: true };
}

export { formatInChild, formatRanges, missingPrettierNote, projectBoundary, scriptFile };
