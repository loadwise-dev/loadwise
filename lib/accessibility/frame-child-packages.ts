import { isUtf8 } from 'node:buffer';
import fs from 'node:fs';
import path from 'node:path';
import type { Identifier } from 'typescript';
import { importedFrom } from '../security/bindings.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { ts } from '../shared/analysis/compiler.js';
import { isRecord } from '../shared/system/is-record.js';
import type { CheckerAdapter, ProgramAdapter } from '../shared/types.js';
import type { ProviderContract } from './frame-children.js';

const documentedKbarVersion = '0.1.0-beta.36';
const manifestBytes = 512 * 1024;
const lockfileBytes = 2 * 1024 * 1024;
const projectPackages = new WeakMap<ProgramAdapter, Map<string, boolean>>();

function readPackageText(file: string, byteLimit: number): string | undefined {
  const entry = fs.lstatSync(file, { throwIfNoEntry: false, bigint: true });
  if (!entry?.isFile() || entry.size > BigInt(byteLimit)) return;
  // A checkout can be reached through a junction. Keep rejecting links at the manifest or lockfile itself.
  const expected = path.join(fs.realpathSync.native(path.dirname(file)), path.basename(file));
  if (path.relative(expected, fs.realpathSync.native(file))) return;
  const { O_RDONLY, O_NONBLOCK, O_NOFOLLOW } = fs.constants;
  const descriptor = fs.openSync(file, O_RDONLY | O_NONBLOCK | (O_NOFOLLOW ?? 0));
  try {
    const opened = fs.fstatSync(descriptor, { bigint: true });
    if (!opened.isFile() || opened.dev !== entry.dev || opened.ino !== entry.ino || opened.size !== entry.size) return;
    const bytes = Buffer.alloc(Number(entry.size) + 1);
    let length = 0;
    while (length < bytes.length) {
      const count = fs.readSync(descriptor, bytes, length, bytes.length - length, null);
      if (!count) break;
      length += count;
    }
    if (length !== bytes.length - 1) return;
    const complete = bytes.subarray(0, length);
    if (isUtf8(complete)) return complete.toString('utf8');
  } finally {
    fs.closeSync(descriptor);
  }
}

function repositoryBoundary(directory: string): boolean {
  return (
    directory === path.dirname(directory) || !!fs.lstatSync(path.join(directory, '.git'), { throwIfNoEntry: false })
  );
}

function readManifest(file: string): Record<string, unknown> | undefined {
  const text = readPackageText(file, manifestBytes);
  if (!text) return;
  const manifest: unknown = JSON.parse(text);
  if (isRecord(manifest)) return manifest;
}

function nearestManifest(file: string): string | undefined {
  for (let directory = path.dirname(file); ; directory = path.dirname(directory)) {
    const manifest = path.join(directory, 'package.json');
    if (fs.lstatSync(manifest, { throwIfNoEntry: false })) return manifest;
    if (repositoryBoundary(directory)) return;
  }
}

function hasUnpatchedPin(manifestPath: string): boolean {
  const manifest = readManifest(manifestPath);
  if (!isRecord(manifest?.dependencies) || manifest.dependencies.kbar !== documentedKbarVersion) return false;
  for (let directory = path.dirname(manifestPath); ; directory = path.dirname(directory)) {
    const lockfile = path.join(directory, 'yarn.lock');
    if (fs.lstatSync(lockfile, { throwIfNoEntry: false })) {
      const root = readManifest(path.join(directory, 'package.json'));
      if (
        !root ||
        (isRecord(root.resolutions) && Object.keys(root.resolutions).some((resolution) => resolution.includes('kbar')))
      )
        return false;
      const lock = readPackageText(lockfile, lockfileBytes);
      if (!lock) return false;
      const locator = `kbar@npm:${documentedKbarVersion}`;
      const lines = lock.split(/\r?\n/);
      const start = lines.indexOf(`"${locator}":`);
      const version = `  version: ${documentedKbarVersion}`;
      return (
        start >= 0 &&
        !lock.includes('kbar@patch:') &&
        !lock.includes('patch:kbar') &&
        lines[start + 1] === version &&
        lines[start + 2] === `  resolution: "${locator}"`
      );
    }
    if (repositoryBoundary(directory)) return false;
  }
}

function hasPinnedProviderOwner(declarationFile: string): boolean {
  const owner = nearestManifest(fs.realpathSync.native(declarationFile));
  if (!owner || !/[/\\]node_modules[/\\]kbar[/\\]package\.json$/i.test(owner)) return false;
  const installed = readManifest(owner);
  return installed?.name === 'kbar' && installed.version === documentedKbarVersion;
}

function isNextAppRoute(file: string): boolean {
  try {
    const owner = nearestManifest(file);
    if (!owner) return false;
    const relative = path.relative(path.dirname(owner), file).replaceAll('\\', '/');
    if (!/^(?:src\/)?app\/(?:.*\/)?page\.[jt]sx$/i.test(relative)) return false;
    const manifest = readManifest(owner);
    return isRecord(manifest?.dependencies) && typeof manifest.dependencies.next === 'string';
  } catch {
    return false;
  }
}

function knownProvider(program: ProgramAdapter): ProviderContract {
  return (tag: Identifier, checker: CheckerAdapter) => {
    const binding = importedFrom(tag, checker);
    if (binding?.module !== 'kbar' || binding.exported !== 'KBarProvider') return false;
    if (
      Object.keys(program.getCompilerOptions().paths ?? {}).some((pattern) => {
        if (pattern === 'kbar') return true;
        const split = pattern.indexOf('*');
        return split >= 0 && 'kbar'.startsWith(pattern.slice(0, split)) && 'kbar'.endsWith(pattern.slice(split + 1));
      })
    )
      return false;
    const tagSymbol = checker.getSymbolAtLocation(tag);
    if (!tagSymbol || !hasBitFlag(tagSymbol.flags, ts.SymbolFlags.Alias)) return false;
    const resolved = checker.getAliasedSymbol(tagSymbol);
    const declaration = resolved.valueDeclaration ?? resolved.declarations?.[0];
    try {
      if (declaration && !hasPinnedProviderOwner(declaration.getSourceFile().fileName)) return false;
      const owner = nearestManifest(tag.getSourceFile().fileName);
      if (!owner) return false;
      let known = projectPackages.get(program);
      if (!known) {
        known = new Map();
        projectPackages.set(program, known);
      }
      if (!known.has(owner)) known.set(owner, hasUnpatchedPin(owner));
      return known.get(owner) === true;
    } catch {
      return false;
    }
  };
}

export { isNextAppRoute, knownProvider };
