import { valid as validVersion } from 'semver';
import { noteOnce } from '../../shared/reporting/coverage-notes.js';
import type { LockfilePackage } from '../types/lockfile.js';

const publicCargoSources = new Set([
  'registry+https://github.com/rust-lang/crates.io-index',
  'registry+https://index.crates.io/',
  'sparse+https://index.crates.io/',
]);

interface CargoPin {
  line: number;
  name?: string;
  version?: string;
  source?: string;
  replaced?: boolean;
}

function recordCargoIdentity(pin: CargoPin, line: string): void {
  if (/^(?:replace|"replace"|'replace')\s*=/.test(line)) {
    pin.replaced = true;
    return;
  }
  const identity = /^(name|version|source)\s*=\s*"([^"]+)"\s*(?:#.*)?$/.exec(line);
  if (!identity) return;
  const [, field, value] = identity;
  if (field === 'name' || field === 'version' || field === 'source') pin[field] = value;
}

// Cargo emits canonical package tables with quoted identities and an integer format version.
function parseCargoLock(
  text: string,
  { filename, onSkipped }: { filename: string; onSkipped?: (count: number) => void },
): LockfilePackage[] {
  const pins: CargoPin[] = [];
  let format: number | undefined;
  let pin: CargoPin | undefined;
  for (const [index, textLine] of text.split(/\r?\n/).entries()) {
    const line = textLine.trim();
    if (line.startsWith('[')) {
      pin = /^\[\[package\]\]\s*(?:#.*)?$/.test(line) ? { line: index + 1 } : undefined;
      if (pin) pins.push(pin);
      continue;
    }
    if (pin) {
      recordCargoIdentity(pin, line);
    } else if (format === undefined && pins.length === 0) {
      const version = /^version\s*=\s*(\d+)\s*(?:#.*)?$/.exec(line)?.[1];
      if (version !== undefined) format = Number(version);
    }
  }
  if (format !== 3 && format !== 4) {
    throw new Error(`Cargo.lock version ${format ?? 'unknown'} is not supported; use Cargo lockfile version 3 or 4.`);
  }
  const packages = new Map<string, LockfilePackage>();
  let skipped = 0;
  for (const { name, version, source, replaced, line } of pins) {
    // Workspace members, the root crate and path dependencies have no source and no registry advisories.
    if (!source && !replaced) continue;
    if (
      replaced ||
      !name ||
      !/^[a-z0-9_-]+$/i.test(name) ||
      !version ||
      !validVersion(version) ||
      !source ||
      !publicCargoSources.has(source)
    ) {
      skipped++;
      continue;
    }
    packages.set(`${name}@${version}`, {
      name,
      version,
      ecosystem: 'crates.io',
      line,
      direct: false,
      dev: false,
      productionReachability: 'unknown',
      declarations: [],
    });
  }
  if (skipped) {
    onSkipped?.(skipped);
    noteOnce(
      `${filename}:cargo-advisory-inputs`,
      `Note: ${skipped} unqueried Cargo identities in ${filename} were replaced, non-public or unresolved.`,
    );
  }
  return [...packages.values()];
}

export { parseCargoLock };
