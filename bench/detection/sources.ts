// Reads the detection bench's shared manifests and known-failures file together with their `.d` fragment
// directories, so a pull request adds its entries in a file of its own instead of editing lines that every
// other open branch edits too. Files load in sorted name order, and a rule or failure defined twice fails.

import fs from 'node:fs';
import path from 'node:path';
import type { Pillar } from '../../lib/shared/types.js';

export interface RuleEntry {
  ruleId: string;
  pillar: Pillar;
  highImpact?: boolean;
  projects: string[];
}

// Each case is `<project>/<file>:<line>`, the location a marker targets.
export interface RuleCases {
  expect: string[];
  clean: string[];
}

export interface Baseline {
  failures: Set<string>;
  inventory: Record<string, RuleCases>;
  // The file that lists each failure and each rule's inventory, so a message names the file to edit.
  failureSources: Map<string, string>;
  inventorySources: Map<string, string>;
  fragmentDirectory: string;
}

// manifest.json holds the performance rules; each other checker keeps its rules in manifest-<checker>.json.
const MANIFEST_NAME = /^manifest(?:-[a-z0-9]+)?\.json$/;
const FRAGMENT_NAME = /\.json$/;

const readJson = (file: string) => JSON.parse(fs.readFileSync(file, 'utf8'));
const isStringList = (value: unknown) => Array.isArray(value) && value.every((item) => typeof item === 'string');

// The `<name>.d` directory beside a shared file.
function fragmentDirectoryOf(file: string): string {
  return path.join(path.dirname(file), `${path.basename(file, '.json')}.d`);
}

// A missing directory holds no fragments.
function fragmentFiles(directory: string): string[] {
  if (!fs.existsSync(directory)) return [];
  return fs
    .readdirSync(directory)
    .filter((name) => FRAGMENT_NAME.test(name))
    .sort()
    .map((name) => path.join(directory, name));
}

function claim(owners: Map<string, string>, key: string, file: string, description: string): void {
  const owner = owners.get(key);
  if (owner) throw new Error(`${description} is defined in both ${owner} and ${file}.`);
  owners.set(key, file);
}

// Every rule entry of manifest*.json in the directory, then of each manifest.d/*.json fragment.
export function readManifest(directory: string): RuleEntry[] {
  const sharedFiles = fs
    .readdirSync(directory)
    .filter((name) => MANIFEST_NAME.test(name))
    .sort()
    .map((name) => path.join(directory, name));
  const owners = new Map<string, string>();
  return [...sharedFiles, ...fragmentFiles(path.join(directory, 'manifest.d'))].flatMap((file): RuleEntry[] => {
    const { rules } = readJson(file);
    if (!Array.isArray(rules)) throw new Error(`${file} must hold a "rules" array.`);
    for (const rule of rules) claim(owners, rule.ruleId, file, `Detection rule ${rule.ruleId}`);
    return rules;
  });
}

function isInventory(value: unknown): value is Record<string, RuleCases> {
  return (
    typeof value === 'object' &&
    value !== null &&
    Object.values(value).every((cases: Partial<RuleCases>) => isStringList(cases?.expect) && isStringList(cases?.clean))
  );
}

function readBaselineFile(file: string): { failures: string[]; inventory: Record<string, RuleCases> } {
  const parsed: { failures?: unknown; inventory?: unknown } = readJson(file);
  if (!Array.isArray(parsed.failures) || !parsed.failures.every((failure) => typeof failure === 'string'))
    throw new Error(`${file} must hold a "failures" array of strings.`);
  if (!isInventory(parsed.inventory))
    throw new Error(`${file} must hold an "inventory" object of { "expect": [...], "clean": [...] } per rule.`);
  return { failures: parsed.failures, inventory: parsed.inventory };
}

// The known-failures file lists the misses and false positives the current rules still have, in the same
// `MISS <rule> <project>/<file>:<line>` and `FP ...` form the runner prints, so CI fails only on new ones.
// Its inventory pins every rule's expect and clean cases, so dropping or swapping a manifest entry or a
// marker fails the gate instead of quietly changing the comparison set. Fragments in `<name>.d/` share
// its format and add to it.
export function readBaseline(file: string): Baseline {
  const baseline: Baseline = {
    failures: new Set(),
    inventory: {},
    failureSources: new Map(),
    inventorySources: new Map(),
    fragmentDirectory: fragmentDirectoryOf(file),
  };
  for (const source of [file, ...fragmentFiles(baseline.fragmentDirectory)]) {
    const { failures, inventory } = readBaselineFile(source);
    for (const failure of failures) {
      claim(baseline.failureSources, failure, source, `Known failure "${failure}"`);
      baseline.failures.add(failure);
    }
    for (const [ruleId, cases] of Object.entries(inventory)) {
      claim(baseline.inventorySources, ruleId, source, `The inventory of ${ruleId}`);
      baseline.inventory[ruleId] = cases;
    }
  }
  return baseline;
}

// The file that already lists the rule's inventory, or a new fragment for a rule that has none yet.
export function inventoryFile(baseline: Baseline, ruleId: string): string {
  return (
    baseline.inventorySources.get(ruleId) ?? `a new fragment ${path.join(baseline.fragmentDirectory, '<change>.json')}`
  );
}
