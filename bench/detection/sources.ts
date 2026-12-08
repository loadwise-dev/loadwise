// Reads the detection bench's shared manifests and known-failures file together with their `.d` fragment
// directories, so a pull request adds rules, projects and cases in a file of its own instead of editing lines
// that every other open branch edits too. Files load in sorted name order. A fragment may extend a rule another
// file lists, but the same project, case or failure listed twice fails, naming both files.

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
  // The file that lists each failure, each `<rule> <case>` and each rule's inventory, so a message names the
  // file to edit.
  failureSources: Map<string, string>;
  caseSources: Map<string, string>;
  ruleSources: Map<string, string[]>;
  fragmentDirectory: string;
}

export interface InventoryChange {
  ruleId: string;
  // The `<project>/<file>:<line>` case the change is about, when it is about one.
  location?: string;
  message: string;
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

// A rule another file already lists may only gain projects, with the same pillar and impact.
function assertSameRule(rule: RuleEntry, entry: RuleEntry, file: string, ruleFile: string | undefined): void {
  if (entry.pillar === rule.pillar && (entry.highImpact ?? rule.highImpact === true) === (rule.highImpact === true))
    return;
  throw new Error(`Detection rule ${rule.ruleId} in ${file} differs in pillar or highImpact from ${ruleFile}.`);
}

// Every rule entry of manifest*.json in the directory, then of each manifest.d/*.json fragment.
export function readManifest(directory: string): RuleEntry[] {
  const sharedFiles = fs
    .readdirSync(directory)
    .filter((name) => MANIFEST_NAME.test(name))
    .sort()
    .map((name) => path.join(directory, name));
  const rules = new Map<string, RuleEntry>();
  const ruleFiles = new Map<string, string>();
  const projectFiles = new Map<string, string>();
  for (const file of [...sharedFiles, ...fragmentFiles(path.join(directory, 'manifest.d'))]) {
    const entries: RuleEntry[] = readJson(file).rules;
    if (!Array.isArray(entries)) throw new Error(`${file} must hold a "rules" array.`);
    for (const entry of entries) {
      const listed = rules.get(entry.ruleId);
      if (listed) assertSameRule(listed, entry, file, ruleFiles.get(entry.ruleId));
      const rule = listed ?? { ...entry, projects: [] };
      rules.set(entry.ruleId, rule);
      ruleFiles.set(entry.ruleId, ruleFiles.get(entry.ruleId) ?? file);
      for (const project of entry.projects) {
        claim(projectFiles, `${entry.ruleId} ${project}`, file, `Project ${project} of detection rule ${entry.ruleId}`);
        rule.projects.push(project);
      }
    }
  }
  return [...rules.values()];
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
    caseSources: new Map(),
    ruleSources: new Map(),
    fragmentDirectory: fragmentDirectoryOf(file),
  };
  for (const source of [file, ...fragmentFiles(baseline.fragmentDirectory)]) {
    const { failures, inventory } = readBaselineFile(source);
    for (const failure of failures) {
      claim(baseline.failureSources, failure, source, `Known failure "${failure}"`);
      baseline.failures.add(failure);
    }
    for (const [ruleId, cases] of Object.entries(inventory)) addInventory(baseline, ruleId, cases, source);
  }
  return baseline;
}

// Unions a rule's expect and clean cases with what earlier files listed; one case in two places fails.
function addInventory(baseline: Baseline, ruleId: string, cases: RuleCases, source: string): void {
  const listed = (baseline.inventory[ruleId] ??= { expect: [], clean: [] });
  baseline.ruleSources.set(ruleId, [...(baseline.ruleSources.get(ruleId) ?? []), source]);
  for (const kind of ['expect', 'clean'] as const) {
    for (const location of cases[kind]) {
      claim(baseline.caseSources, `${ruleId} ${location}`, source, `Inventory case ${location} of ${ruleId}`);
      listed[kind].push(location);
    }
  }
}

// The file that holds the case, or the rule's inventory, that a change is about; otherwise a fragment to add.
export function inventoryFile(baseline: Baseline, change: Omit<InventoryChange, 'message'>): string {
  const holder = change.location
    ? baseline.caseSources.get(`${change.ruleId} ${change.location}`)
    : baseline.ruleSources.get(change.ruleId)?.join(' and ');
  return holder ?? `a fragment ${path.join(baseline.fragmentDirectory, '<change>.json')}`;
}
