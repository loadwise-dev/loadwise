// Suggests a `security.models` entry when several false-positive verdicts for a rule the models cover go through
// the same project helper. The suggestion is only text for a person to review: nothing here writes a config.
import fs from 'node:fs';
import path from 'node:path';
import { coveredRules, ruleSinkKinds } from '../project-model-rules.js';
import { syntaxBatch } from '../system/syntax-engine.js';
import type { ImportedCall } from '../system/syntax-engine.js';
import { normalizeSlashes } from '../system/posix-path.js';
import { findProjectRoot } from '../fix/history-store.js';
import { listVerdicts } from './remembered-verdicts.js';
import type { ModelGroup } from '../project-models.js';
import type { SinkKind } from '../types.js';

/** A place a false-positive verdict's trace passes through: an absolute file and a one-based line. */
interface TraceSite {
  file: string;
  line: number;
}

/** One false-positive verdict and the places its trace passes through, the flagged line included. */
interface FalsePositiveVerdict {
  ruleId: string;
  sites: readonly TraceSite[];
}

interface ModelSuggestion {
  group: ModelGroup;
  /** The object to paste into `security.models.<group>`. */
  entry: { module: string; export: string; kinds?: SinkKind[] };
  verdicts: number;
  ruleIds: string[];
}

/** Verdicts through one helper needed before it is worth suggesting; fewer may be coincidence. */
const minimumVerdicts = 3;
// Sink kinds of the rules ruleSinkKinds leaves to the kind the rule traces under.
const tracedKindByRule: Readonly<Record<string, SinkKind>> = {
  'command-injection': 'shell',
  'path-traversal': 'path',
  'ssrf-request-url': 'url',
  'reflected-xss-response': 'html',
  'xpath-injection': 'xpath',
  'code-injection': 'code',
  'template-injection': 'template',
  'zip-slip-extraction': 'archive-path',
};
const sourceExtension = /\.[cm]?[jt]sx?$/;
const moduleExtensions = ['.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];

interface ModelFor {
  group: ModelGroup;
  kind?: SinkKind;
}

function modelFor(ruleId: string): ModelFor | undefined {
  const covered = coveredRules.get(ruleId);
  if (covered) return { group: covered.group };
  const kind = ruleSinkKinds.has(ruleId) ? ruleSinkKinds.get(ruleId) : tracedKindByRule[ruleId];
  return kind ? { group: 'sanitizers', kind } : undefined;
}

function projectModule(fromFile: string, specifier: string, projectRoot: string): string | undefined {
  if (!specifier.startsWith('.')) return;
  const target = path.resolve(path.dirname(fromFile), specifier).replace(sourceExtension, '');
  const exists = [
    target,
    ...moduleExtensions.map((extension) => target + extension),
    ...moduleExtensions.map((extension) => path.join(target, 'index' + extension)),
  ].some((candidate) => fs.statSync(candidate, { throwIfNoEntry: false })?.isFile());
  const relative = normalizeSlashes(path.relative(projectRoot, target));
  if (!exists || relative.startsWith('..') || path.isAbsolute(relative) || relative.split('/').includes('node_modules'))
    return;
  return './' + relative;
}

interface HelperCall {
  module: string;
  export: string;
}

// The helper a call goes through, when it is imported from this project.
function projectHelper(call: ImportedCall, fromFile: string, projectRoot: string): HelperCall | undefined {
  const namespaced = call.exported === '*';
  const exported = namespaced ? call.member : call.exported;
  const module = exported && projectModule(fromFile, call.module, projectRoot);
  // A named import called as `helper.method()` calls a method, not the helper.
  if (module && exported && Boolean(call.member) === namespaced) return { module, export: exported };
}

function readSource(file: string): string | undefined {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return undefined;
  }
}

/** The helpers imported from this project that the code at each site calls, asked of the engine in one request. */
function helperCalls(sites: readonly TraceSite[], projectRoot: string): (site: TraceSite) => readonly HelperCall[] {
  const linesByFile = new Map<string, Set<number>>();
  for (const { file, line } of sites) linesByFile.set(file, (linesByFile.get(file) ?? new Set()).add(line));
  const sources = [...linesByFile].flatMap(([file, lines]) => {
    const text = readSource(file);
    return text === undefined ? [] : [{ file, text, lines: [...lines] }];
  });
  const found = new Map<string, HelperCall[]>();
  const lineKey = ({ file, line }: TraceSite) => file + '\0' + line;
  syntaxBatch('importedCalls', sources).forEach((answer, index) => {
    if (answer instanceof Error) throw answer;
    const { file, lines } = sources[index];
    lines.forEach((line, position) => {
      const helpers = answer.calls[position].flatMap((call) => projectHelper(call, file, projectRoot) ?? []);
      found.set(lineKey({ file, line }), helpers);
    });
  });
  return (site) => found.get(lineKey(site)) ?? [];
}

/** The entries to review, for helpers that at least `minimumVerdicts` false-positive verdicts go through. */
function suggestModels(verdicts: readonly FalsePositiveVerdict[], projectRoot: string): ModelSuggestion[] {
  const groups = new Map<string, { suggestion: ModelSuggestion }>();
  const modelled = verdicts.flatMap((verdict) => {
    const model = modelFor(verdict.ruleId);
    return model ? [{ verdict, model }] : [];
  });
  // Too few to suggest anything, so no source needs reading.
  if (modelled.length < minimumVerdicts) return [];
  const helpersAt = helperCalls(
    modelled.flatMap(({ verdict }) => verdict.sites),
    projectRoot,
  );
  for (const { verdict, model } of modelled) {
    const helpers = new Map(
      verdict.sites.flatMap(helpersAt).map((helper) => [`${helper.module}#${helper.export}`, helper]),
    );
    for (const [key, helper] of helpers) {
      const groupKey = `${model.group}\0${key}`;
      const found = groups.get(groupKey) ?? {
        suggestion: {
          group: model.group,
          entry: { module: helper.module, export: helper.export },
          verdicts: 0,
          ruleIds: [],
        },
      };
      groups.set(groupKey, found);
      found.suggestion.verdicts++;
      if (!found.suggestion.ruleIds.includes(verdict.ruleId)) found.suggestion.ruleIds.push(verdict.ruleId);
      if (model.kind)
        found.suggestion.entry.kinds = [...new Set([...(found.suggestion.entry.kinds ?? []), model.kind])];
    }
  }
  return [...groups.values()]
    .map(({ suggestion }) => suggestion)
    .filter((suggestion) => suggestion.verdicts >= minimumVerdicts)
    .sort((left, right) => right.verdicts - left.verdicts || left.entry.module.localeCompare(right.entry.module));
}

/** The false-positive verdicts saved for `project`, each at its flagged line; `extraSites` adds known trace steps. */
function savedFalsePositives(
  project: string,
  extraSites: ReadonlyMap<string, readonly TraceSite[]> = new Map(),
): FalsePositiveVerdict[] {
  const root = findProjectRoot(project);
  return listVerdicts(project)
    .filter(({ status, line }) => status === 'false-positive' && line !== undefined)
    .map(({ ruleId, file, line }) => {
      const flagged = { file: path.resolve(root, file), line: line ?? 0 };
      return { ruleId, sites: [flagged, ...(extraSites.get(siteKey(ruleId, flagged)) ?? [])] };
    });
}

/** Identifies a flagged line, so trace steps found in a scan attach to the saved verdict for it. */
function siteKey(ruleId: string, site: TraceSite): string {
  return [ruleId, path.resolve(site.file), site.line].join('\0');
}

function formatSuggestions(suggestions: readonly ModelSuggestion[]): string[] {
  return suggestions.flatMap(({ group, entry, verdicts, ruleIds }) => [
    `Suggested security.models entry (a suggestion to review; Loadwise never applies it): ${verdicts} false-positive verdicts for ${ruleIds.join(', ')} go through ${entry.export} in ${entry.module}.`,
    ...JSON.stringify({ security: { models: { [group]: [entry] } } }, null, 2)
      .split('\n')
      .map((line) => '  ' + line),
    `  Add it only if ${entry.export} makes the value safe for every caller, then a covered finding becomes contextual instead of repeating.`,
  ]);
}

export { formatSuggestions, helperCalls, minimumVerdicts, savedFalsePositives, siteKey, suggestModels };
export type { FalsePositiveVerdict, ModelSuggestion, TraceSite };
