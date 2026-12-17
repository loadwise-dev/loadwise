// Content fingerprints of the files and configs a scan-cache key holds: plain files, links, TypeScript project
// configs with everything they extend, and Loadwise configs as the checker would load them.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { configFileName, jsoncConfigFileName, loadConfig } from '../config.js';
import { normalizeSlashes } from '../system/posix-path.js';

type ProjectConfigReader = (filename: string) => string | undefined;

const baselineName = 'loadwise-baseline.json';
const loadwiseConfigNames = [baselineName, configFileName, jsoncConfigFileName];

// No checker reads these, so they are listed by size alone instead of being read.
const binaryExtensions = new Set(
  '.png .jpg .jpeg .gif .webp .ico .bmp .pdf .zip .gz .tgz .7z .woff .woff2 .ttf .eot .otf .mp3 .mp4 .mov .webm .wasm'.split(
    ' ',
  ),
);

function sha256(content: string | Buffer): string {
  return crypto.createHash('sha256').update(content).digest('hex');
}

// Every config file TypeScript read for a fingerprint is keyed by its contents, so a checker may read it freely.
function recordingReader(read: ProjectConfigReader, files: Set<string>): ProjectConfigReader {
  return (filename) => {
    files.add(filename);
    return read(filename);
  };
}

const maxHashedFileBytes = 16 * 1024 * 1024;
const maxRememberedProjectConfigs = 128;
const maxRememberedConfigBytes = 1024 * 1024;

function projectConfigReader(): ProjectConfigReader {
  const contents = new Map<string, string>();
  let remaining = maxRememberedConfigBytes;
  return (filename) => {
    // TypeScript uses slash-separated drive paths even when Git and Node used backslashes.
    const key = process.platform === 'win32' && /^[a-z]:[\\/]/i.test(filename) ? normalizeSlashes(filename) : filename;
    const cached = contents.get(key);
    if (cached !== undefined) return cached;
    const text = ts.sys.readFile(filename);
    if (text !== undefined && contents.size < maxRememberedProjectConfigs) {
      const bytes = Buffer.byteLength(text);
      if (bytes <= remaining) {
        contents.set(key, text);
        remaining -= bytes;
      }
    }
    return text;
  };
}

// Use TypeScript's resolver for JSONC, arrays of bases and package-based inheritance. The
// repository snapshot covers source files already, so resolving configs must not glob the project.
function projectFingerprint(absolute: string, readProjectConfig: ProjectConfigReader): string {
  const hash = crypto.createHash('sha256');
  const readFile = (filename: string): string | undefined => {
    const text = readProjectConfig(filename);
    hash.update(JSON.stringify([filename, text ?? null]));
    return text;
  };
  const config = ts.readJsonConfigFile(absolute, readFile);
  ts.parseJsonSourceFileConfigFileContent(
    config,
    { ...ts.sys, readFile, readDirectory: () => [] },
    path.dirname(absolute),
    {},
    absolute,
  );
  return hash.digest('hex');
}

function fileHash(
  absolute: string,
  existingStat?: fs.Stats,
  namedConfig = false,
  readProjectConfig = ts.sys.readFile,
): string | undefined {
  try {
    const stat = existingStat ?? fs.lstatSync(absolute);
    if (
      (namedConfig || /^[jt]sconfig(?:\..+)?\.json$/i.test(path.basename(absolute))) &&
      (stat.isFile() || stat.isSymbolicLink())
    ) {
      return projectFingerprint(absolute, readProjectConfig);
    }
    if (stat.isSymbolicLink()) return linkHash(absolute);
    if (stat.isDirectory()) return undefined;
    if (!stat.isFile()) return `special:${stat.mode}`;
    if (binaryExtensions.has(path.extname(absolute).toLowerCase()) || stat.size > maxHashedFileBytes) {
      return `size:${stat.size}:${stat.mtimeMs}`;
    }
    return sha256(fs.readFileSync(absolute));
  } catch {
    // Deleted tracked files and unreadable entries still count as distinct states.
    return 'missing';
  }
}

// Checkers read through a link, so a linked file is keyed by its contents as well as by where it points.
function linkHash(absolute: string): string {
  const link = `symlink:${sha256(fs.readlinkSync(absolute))}`;
  const target = fs.statSync(absolute, { throwIfNoEntry: false });
  return target?.isFile() ? `${link}:${fileHash(absolute, target)}` : link;
}

type ConfigEntry = { entry?: string; unfingerprintable?: true };

// Every caller that relies on the default passes one of loadwiseConfigNames.
function configFileEntry(candidate: string, loadwiseConfig = path.basename(candidate) !== baselineName): ConfigEntry {
  let stat: fs.Stats | undefined;
  try {
    stat = fs.statSync(candidate, { throwIfNoEntry: false });
  } catch {
    // An inaccessible config cannot be fingerprinted, so bypass the cache.
    return { unfingerprintable: true };
  }
  if (!stat?.isFile()) return {};
  // Pass the statSync result (which follows symlinks) so symlinked configs hash target contents.
  let hash: string | undefined;
  if (loadwiseConfig) {
    try {
      hash = sha256(JSON.stringify(loadConfig({ directory: path.dirname(candidate), explicit: candidate })));
    } catch {
      return { unfingerprintable: true };
    }
  } else {
    hash = fileHash(candidate, stat);
  }
  if (!hash || hash === 'missing') return { unfingerprintable: true };
  return { entry: `${candidate}\0${hash}` };
}

function directoryConfigFingerprint(directory: string, stopAt: string): string | undefined {
  const entries: string[] = [];
  let current = path.resolve(directory);
  const boundary = path.resolve(stopAt);
  while (true) {
    for (const configName of loadwiseConfigNames) {
      const result = configFileEntry(path.join(current, configName));
      if (result.unfingerprintable) return undefined;
      if (result.entry) entries.push(result.entry);
    }
    if (current === boundary) break;
    const parent = path.dirname(current);
    if (parent === current) break;
    current = parent;
  }
  return entries.join('\0');
}

export {
  configFileEntry,
  directoryConfigFingerprint,
  fileHash,
  loadwiseConfigNames,
  projectConfigReader,
  recordingReader,
  sha256,
};
export type { ProjectConfigReader };
