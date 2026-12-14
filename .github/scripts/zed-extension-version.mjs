import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// The Zed extension has its own version, bumped only when files under integrations/zed change.
const ZED_DIR = 'integrations/zed';
const MANIFEST = `${ZED_DIR}/extension.toml`;
const CARGO_MANIFEST = `${ZED_DIR}/Cargo.toml`;

export function manifestVersion(toml, section = '') {
  let table = '';
  for (const line of toml.split(/\r?\n/)) {
    const header = /^\s*\[([^\]]+)\]/.exec(line);
    if (header) table = header[1].trim();
    if (table !== section) continue;
    const version = /^\s*version\s*=\s*(["'])([^"']+)\1\s*(?:#.*)?$/.exec(line);
    if (version) return version[2];
  }
}

export function zedVersionError(changedFiles, previousManifest, currentManifest, cargoManifest) {
  const current = manifestVersion(currentManifest);
  if (!current || current !== manifestVersion(cargoManifest, 'package'))
    return `${MANIFEST} and ${CARGO_MANIFEST} must declare the same version.`;
  if (changedFiles.length === 0) return undefined;
  if (previousManifest === undefined) return undefined;
  const previous = manifestVersion(previousManifest);
  if (!previous) return `Could not read the previous version of ${MANIFEST}.`;
  if (previous !== current) return undefined;
  return `${changedFiles.join(', ')} changed since the last release, but ${MANIFEST} still has version ${previous}. Bump its version.`;
}

const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).trim();

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  // HEAD is the tagged release commit, so the previous release tag is found from its parent.
  const previousTag = git('describe', '--tags', '--abbrev=0', '--match', 'v*.*.*', 'HEAD^');
  const changedFiles = git('diff', '--name-only', previousTag, 'HEAD', '--', ZED_DIR).split('\n').filter(Boolean);
  let previousManifest;
  try {
    previousManifest = git('show', `${previousTag}:${MANIFEST}`);
  } catch {
    previousManifest = undefined;
  }
  const error = zedVersionError(
    changedFiles,
    previousManifest,
    fs.readFileSync(MANIFEST, 'utf8'),
    fs.readFileSync(CARGO_MANIFEST, 'utf8'),
  );
  if (error) {
    console.error(error);
    process.exitCode = 1;
  }
}
