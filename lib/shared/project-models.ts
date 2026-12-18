// `security.models` in loadwise.config.json: the functions a project declares as sanitizers,
// validators, rate limiters, CSRF protections or authentication checks, modelled on CodeQL's
// Models-as-Data barriers. A declaration can only move an existing finding to the contextual list;
// it never creates one. This file holds the shape and its validation; lib/security/project-models.ts
// resolves the declarations against a program.
import { isRecord } from './system/is-record.js';
import { didYouMean } from './system/nearest-match.js';
import type { SinkKind } from './types.js';

// Keyed by every SinkKind so a kind added to the taint engine fails to compile until it is listed.
const sinkKindNames: Record<SinkKind, true> = {
  sql: true,
  nosql: true,
  ldap: true,
  shell: true,
  executable: true,
  'secret-comparison': true,
  code: true,
  regex: true,
  'regex-subject': true,
  url: true,
  redirect: true,
  path: true,
  xpath: true,
  'archive-path': true,
  html: true,
  header: true,
  'proto-key': true,
  'mass-assignment': true,
  template: true,
  'trust-boundary': true,
};
const modelSinkKinds = Object.keys(sinkKindNames);

const modelGroups = ['sanitizers', 'validators', 'rateLimiters', 'csrfProtections', 'authChecks'] as const;
type ModelGroup = (typeof modelGroups)[number];

/** A function, or a method of an exported class, interface or object, named by where it lives. */
interface ModelTarget {
  /** A module specifier as imports write it, or a path from the config file's folder starting with `./`. */
  module: string;
  /** The exported name, or `default`. With `method`, the class, interface or object that owns it. */
  export: string;
  method?: string;
}

/** A function whose return value is safe for the listed sink kinds. */
interface SanitizerModel extends ModelTarget {
  kinds: readonly SinkKind[];
}

/** What a validator does with a safe value: returns true, returns false, or returns instead of throwing. */
type ValidatorResult = boolean | 'returns';

/** A function that tells whether one argument is safe for the listed sink kinds. */
interface ValidatorModel extends ModelTarget {
  kinds: readonly SinkKind[];
  /** Zero-based index of the checked argument; the first when omitted. */
  argument?: number;
  /** `true` when omitted. */
  safeWhen?: ValidatorResult;
}

interface SecurityModels {
  sanitizers?: readonly SanitizerModel[];
  validators?: readonly ValidatorModel[];
  rateLimiters?: readonly ModelTarget[];
  csrfProtections?: readonly ModelTarget[];
  authChecks?: readonly ModelTarget[];
}

// `~` and `$` start the path aliases bundlers commonly define (`~/utils`, `$lib/server`).
const modulePattern = /^[\w@~$./:#-]+$/;
const namePattern = /^[A-Za-z_$][\w$]*$/;
const targetKeys = ['module', 'export', 'method'];
const keysByGroup: Record<ModelGroup, readonly string[]> = {
  sanitizers: [...targetKeys, 'kinds'],
  validators: [...targetKeys, 'kinds', 'argument', 'safeWhen'],
  rateLimiters: targetKeys,
  csrfProtections: targetKeys,
  authChecks: targetKeys,
};
const groupsWithKinds: ReadonlySet<ModelGroup> = new Set(['sanitizers', 'validators']);
const validatorResults: readonly unknown[] = [true, false, 'returns'];

function isProjectPath(module: string): boolean {
  return module.startsWith('./');
}

// A path must stay inside the project: an absolute path or a `..` segment names a file the scan
// cannot tie to this configuration.
function checkModule(module: unknown, label: string, problems: string[]): void {
  if (typeof module !== 'string' || !modulePattern.test(module)) {
    problems.push(`${label}.module must be a module specifier or a path starting with "./".`);
    return;
  }
  const escapesProject = module.split('/').includes('..') || module.startsWith('/') || /^[A-Za-z]:/.test(module);
  if (escapesProject)
    problems.push(
      `${label}.module "${module}" must be a module specifier as imports write it, or a path inside the project starting with "./".`,
    );
}

function checkKinds(kinds: unknown, label: string, problems: string[]): void {
  if (!Array.isArray(kinds) || !kinds.length) {
    problems.push(`${label}.kinds must be a non-empty array of sink kinds: ${modelSinkKinds.join(', ')}.`);
    return;
  }
  for (const kind of kinds) {
    if (typeof kind === 'string' && modelSinkKinds.includes(kind)) continue;
    const suggestion = typeof kind === 'string' ? didYouMean(kind, modelSinkKinds) : '';
    problems.push(
      `${label}.kinds has unknown sink kind ${JSON.stringify(kind)}; use ${modelSinkKinds.join(', ')}.${suggestion}`,
    );
  }
  if (new Set(kinds).size !== kinds.length) problems.push(`${label}.kinds lists a sink kind twice.`);
}

function checkEntry(entry: unknown, group: ModelGroup, label: string, problems: string[]): string | undefined {
  const allowed = keysByGroup[group];
  if (!isRecord(entry)) {
    problems.push(`${label} must be an object with ${allowed.join(', ')}.`);
    return;
  }
  for (const key of Object.keys(entry)) {
    if (!allowed.includes(key))
      problems.push(
        `unknown key "${key}" in ${label}. Allowed keys: ${allowed.join(', ')}.${didYouMean(key, allowed)}`,
      );
  }
  checkModule(entry.module, label, problems);
  if (typeof entry.export !== 'string' || !namePattern.test(entry.export))
    problems.push(`${label}.export must be an exported name, or "default".`);
  if (Object.hasOwn(entry, 'method') && (typeof entry.method !== 'string' || !namePattern.test(entry.method)))
    problems.push(`${label}.method must be a method name.`);
  if (groupsWithKinds.has(group)) checkKinds(entry.kinds, label, problems);
  if (Object.hasOwn(entry, 'argument') && (!Number.isInteger(entry.argument) || Number(entry.argument) < 0))
    problems.push(`${label}.argument must be a zero-based argument index.`);
  if (Object.hasOwn(entry, 'safeWhen') && !validatorResults.includes(entry.safeWhen))
    problems.push(`${label}.safeWhen must be true, false or "returns".`);
  return JSON.stringify([entry.module, entry.export, entry.method ?? null, entry.argument ?? 0]);
}

/** Adds one message per invalid part of `security.models` to `problems`. */
function validateSecurityModels(models: unknown, problems: string[]): void {
  if (!isRecord(models)) {
    problems.push('security.models must be an object.');
    return;
  }
  for (const [group, entries] of Object.entries(models)) {
    const known = modelGroups.find((name) => name === group);
    if (!known) {
      problems.push(
        `unknown key "${group}" in security.models. Allowed keys: ${modelGroups.join(', ')}.${didYouMean(group, modelGroups)}`,
      );
      continue;
    }
    if (!Array.isArray(entries)) {
      problems.push(`security.models.${group} must be an array.`);
      continue;
    }
    const seen = new Set<string>();
    for (const [index, entry] of entries.entries()) {
      const label = `security.models.${group}[${index}]`;
      const identity = checkEntry(entry, known, label, problems);
      if (identity !== undefined && seen.has(identity)) problems.push(`${label} is a duplicate declaration.`);
      if (identity !== undefined) seen.add(identity);
    }
  }
}

export { isProjectPath, modelGroups, modelSinkKinds, validateSecurityModels };
export type { ModelGroup, ModelTarget, SanitizerModel, SecurityModels, ValidatorModel, ValidatorResult };
