// Builds a concrete rewrite of the flagged code for each finding. Builders see the parsed file and
// return text edits; this module applies them, keeps only fixes whose result still parses, and
// reports the changed lines.
import fs from 'node:fs';
import path from 'node:path';
import { readComponentSource } from '../shared/system/component-source.js';
import { isInComponentScript } from '../shared/analysis/component-scripts.js';
import * as bundled from 'typescript';
import { lineStartsOf, hunksFor, normalize } from '../shared/fix/fix-hunks.js';
import { nodeAtPosition, parseErrorCount, validFix, withWhyComment } from '../shared/fix/site-fix-syntax.js';
import { applySafetyTier } from '../shared/fix/fix-safety-tiers.js';
import { withSyntax } from '../shared/analysis/compiler.js';
import { dropConflictingComments, rememberCommentRow, withoutComment } from '../shared/fix/fix-presentation.js';
import type { Node } from 'typescript';
import type {
  FileTarget,
  Finding,
  FindingFix,
  FixChange,
  FixResult,
  LoadedFile,
  SiteFixBuilder,
} from '../shared/types.js';

type SiteFixLoader = (filename: string) => LoadedFile | null;

interface FixOptions {
  comments?: boolean;
}

/**
 * Where a finding sits: the loaded file, the innermost node there and the offset; empty for
 * findings without a file.
 */
interface FindingLocation {
  entry?: LoadedFile;
  node?: Node;
  findingOffset?: number;
}

interface FileChanges {
  changes: FixChange[];
  commentRow?: number;
}

interface EditedFileInput {
  target: FileTarget;
  finding: Finding;
  entry: LoadedFile | undefined;
  findingOffset: number | undefined;
  result: FixResult;
  load: SiteFixLoader;
  comments: boolean;
}

// Hunks longer than this stop being a readable inline fix; the rule example is shown instead.
const maxHunkLines = 14;
// Edits closer than this many lines print as one hunk so the reader sees the code between them.
const hunkJoinDistance = 3;
// A created file, such as a migration, is shown whole; past this it is no longer a readable inline
// fix.
const maxCreatedFileLines = 40;
const maxBuilderWarnings = 5;

type BuilderRegistryModule = { default: Record<string, SiteFixBuilder> };

// Each builder module with the name a load failure reports.
const builderModuleLoaders: readonly (readonly [string, () => Promise<BuilderRegistryModule>])[] = [
  ['site-fixes/sync-calls', () => import('./site-fixes/sync-calls.js')],
  ['site-fixes/typeorm', () => import('./site-fixes/typeorm.js')],
  ['site-fixes/collections', () => import('./site-fixes/collections.js')],
  ['site-fixes/query-loops', () => import('./site-fixes/query-loops.js')],
  ['site-fixes/batch-loops', () => import('./site-fixes/batch-loops.js')],
  ['site-fixes/error-handling', () => import('./site-fixes/error-handling.js')],
  ['site-fixes/streams', () => import('./site-fixes/streams.js')],
  ['site-fixes/small-rewrites', () => import('./site-fixes/small-rewrites.js')],
  ['site-fixes/query-shapes', () => import('./site-fixes/query-shapes.js')],
  ['site-fixes/list-queries', () => import('./site-fixes/list-queries.js')],
  ['site-fixes/indexes', () => import('./site-fixes/indexes.js')],
  ['site-fixes/writes', () => import('./site-fixes/writes.js')],
  ['site-fixes/service-loops', () => import('./site-fixes/service-loops.js')],
  ['site-fixes/http-timeouts', () => import('./site-fixes/http-timeouts.js')],
  ['site-fixes/literal-awaits', () => import('./site-fixes/literal-awaits.js')],
  ['site-fixes/typeorm-updates', () => import('./site-fixes/typeorm-updates.js')],
  ['site-fixes/queue-loops', () => import('./site-fixes/queue-loops.js')],
  ['site-fixes/last-insert-id', () => import('./site-fixes/last-insert-id.js')],
  ['site-fixes/workbook-decodes', () => import('./site-fixes/workbook-decodes.js')],
  ['site-fixes/upload-limits', () => import('./site-fixes/upload-limits.js')],
  ['site-fixes/llm-max-tokens', () => import('./site-fixes/llm-max-tokens.js')],
  ['site-fixes/frontend-fixes', () => import('./site-fixes/frontend-fixes.js')],
  ['site-fixes/backend-mastery-fixes', () => import('./site-fixes/backend-mastery-fixes.js')],
  ['site-fixes/prisma-aggregates', () => import('./site-fixes/prisma-aggregates.js')],
  ['site-fixes/transaction-io', () => import('./site-fixes/transaction-io.js')],
  ['site-fixes/pure-js-hashing', () => import('./site-fixes/pure-js-hashing.js')],
  ['site-fixes/page-counts', () => import('./site-fixes/page-counts.js')],
  ['site-fixes/redis-keys', () => import('./site-fixes/redis-keys.js')],
  ['site-fixes/promise-catch', () => import('./site-fixes/promise-catch.js')],
  ['site-fixes/delete-preflight', () => import('./site-fixes/delete-preflight.js')],
  ['site-fixes/guard-queries', () => import('./site-fixes/guard-queries.js')],
  ['site-fixes/integrity', () => import('./site-fixes/integrity.js')],
  ['site-fixes/await-before-early-exit', () => import('./site-fixes/await-before-early-exit.js')],
  ['site-fixes/migrations', () => import('./site-fixes/migrations.js')],
  ['site-fixes/database', () => import('./site-fixes/database.js')],
  ['site-fixes/transaction-escape', () => import('./site-fixes/transaction-escape.js')],
  ['site-fixes/json-parse', () => import('./site-fixes/json-parse.js')],
  ['reliability/site-fixes/suspicious-logic', () => import('../reliability/site-fixes/suspicious-logic.js')],
  ['reliability/site-fixes/boundary-access', () => import('../reliability/site-fixes/boundary-access.js')],
  ['reliability/site-fixes/crlf-line-split', () => import('../reliability/site-fixes/crlf-line-split.js')],
  ['reliability/site-fixes/resource-leaks', () => import('../reliability/site-fixes/resource-leaks.js')],
  ['reliability/site-fixes/error-values', () => import('../reliability/site-fixes/error-values.js')],
  ['accessibility/site-fixes/positive-tabindex', () => import('../accessibility/site-fixes/positive-tabindex.js')],
  ['reliability/site-fixes/pool-timeout', () => import('../reliability/site-fixes/pool-timeout.js')],
  ['accessibility/site-fixes/buttons', () => import('../accessibility/site-fixes/buttons.js')],
  ['accessibility/site-fixes/aria-typo', () => import('../accessibility/site-fixes/aria-typo.js')],
  ['accessibility/site-fixes/html-language', () => import('../accessibility/site-fixes/html-language.js')],
  ['accessibility/site-fixes/email-autocomplete', () => import('../accessibility/site-fixes/email-autocomplete.js')],
  ['accessibility/site-fixes/viewport', () => import('../accessibility/site-fixes/viewport.js')],
  ['accessibility/site-fixes/media-autoplay', () => import('../accessibility/site-fixes/media-autoplay.js')],
  ['security/site-fixes/injection', () => import('../security/site-fixes/injection.js')],
  ['security/site-fixes/request-forgery', () => import('../security/site-fixes/request-forgery.js')],
  ['security/site-fixes/auth-crypto', () => import('../security/site-fixes/auth-crypto.js')],
  ['security/site-fixes/secret-comparison', () => import('../security/site-fixes/secret-comparison.js')],
  ['security/site-fixes/exposure', () => import('../security/site-fixes/exposure.js')],
  ['security/site-fixes/error-responses', () => import('../security/site-fixes/error-responses.js')],
  ['security/site-fixes/jwt', () => import('../security/site-fixes/jwt.js')],
  ['security/site-fixes/template-autoescape', () => import('../security/site-fixes/template-autoescape.js')],
  ['security/site-fixes/frontend-security-fixes', () => import('../security/site-fixes/frontend-security-fixes.js')],
  ['security/site-fixes/backend-security-fixes', () => import('../security/site-fixes/backend-security-fixes.js')],
  ['security/site-fixes/files', () => import('../security/site-fixes/files.js')],
];

let builders: Map<string, SiteFixBuilder> | undefined;
let buildersPromise: Promise<Map<string, SiteFixBuilder> | undefined> | undefined;
// Set while some builder modules failed to load; the next load retries them.
let buildersIncomplete = false;

/**
 * Lazily imports all performance and security site-fix registries on first fix generation or
 * application so clean scans pay zero module-load cost.
 */
async function loadBuilders(): Promise<Map<string, SiteFixBuilder> | undefined> {
  if (builders && !buildersIncomplete) return builders;
  buildersPromise ??= Promise.allSettled(builderModuleLoaders.map(([, load]) => load())).then(registerBuilders);
  return buildersPromise;
}

// One module that fails to load removes only its own rules' fixes. The error text can hold private
// paths, so the warning names the module alone.
function registerBuilders(
  results: readonly PromiseSettledResult<BuilderRegistryModule>[],
): Map<string, SiteFixBuilder> | undefined {
  const registered = new Map<string, SiteFixBuilder>();
  const failed: string[] = [];
  for (const [index, result] of results.entries()) {
    if (result.status === 'rejected') failed.push(builderModuleLoaders[index][0]);
    else for (const [ruleId, build] of Object.entries(result.value.default)) registered.set(ruleId, build);
  }
  buildersIncomplete = failed.length > 0;
  if (buildersIncomplete) {
    buildersPromise = undefined;
    console.error(
      `Could not load automatic fix builders from ${failed.join(', ')}. Those findings are available without generated fixes.`,
    );
  }
  if (!registered.size) return undefined;
  builders = registered;
  return registered;
}

function buildersByRule(): Map<string, SiteFixBuilder> {
  if (!builders) throw new Error('Site-fix builders are not loaded; await loadBuilders() first.');
  return builders;
}

const scriptKinds: Record<string, number> = {
  '.ts': 3,
  '.mts': 3,
  '.cts': 3,
  '.tsx': 4,
  '.js': 1,
  '.cjs': 1,
  '.mjs': 1,
  '.jsx': 2,
};

function createFileCache(): SiteFixLoader {
  const files = new Map<string, LoadedFile | null>();
  return function load(filename: string): LoadedFile | null {
    const absolute = path.resolve(filename);
    if (files.has(absolute)) return files.get(absolute) ?? null;
    let entry: LoadedFile | null = null;
    try {
      const extension = path.extname(absolute).toLowerCase();
      const component =
        extension === '.vue'
          ? 'Vue'
          : extension === '.svelte'
            ? 'Svelte'
            : extension === '.astro'
              ? 'Astro'
              : undefined;
      const text = component ? readComponentSource(absolute, component) : fs.readFileSync(absolute, 'utf8');
      entry = { filename, absolute, text, lineStarts: lineStartsOf(text) };
      const scriptKind = scriptKinds[extension];
      if (scriptKind !== undefined) {
        entry.sourceFile = bundled.createSourceFile(absolute, text, bundled.ScriptTarget.Latest, true, scriptKind);
        entry.scriptKind = scriptKind;
      }
    } catch {
      entry = null;
    }
    files.set(absolute, entry);
    return entry;
  };
}

// Builder contract. `build({ finding, node, sourceFile, text, load })` returns `{ edits, note }`
// for the flagged file or `{ targets, note }` for several files, where each edit is `{ start, end,
// text }` in offsets of that file.
// `separateEdits` keeps nearby edits in separate hunks so several fixes can share a common
// insertion.
// - Flagged JS/TS file: `node` is the innermost node at the reported position and `sourceFile` its
// parsed file.
// - Any other flagged file (.prisma schema, .sql migration, ...): `node` and `sourceFile` are
// undefined and
//   `text` is the raw file text; edits are only bounds-checked, there is no parse check.
// - A finding without a file (live-database db-* rules): `node`, `sourceFile` and `text` are
// undefined, so the
//   builder must return `targets`.
// A target `{ file, create: true, text }` creates a new file, such as a migration. It is dropped
// when the file already exists with other content, and a JS/TS file must parse. It becomes the
// change
// `{ file, line: 1, before: '', after: text, create: true }`.
// `comments: false` leaves out the why-comment above the fixed statement. Builders see `comments`
// too: one that writes a comment specific to the site into its edits returns that text, unindented,
// as `comment`.
function buildFix(finding: Finding, load: SiteFixLoader, { comments = true }: FixOptions = {}): FindingFix | undefined {
  const build = buildersByRule().get(finding.ruleId);
  if (!build || build.canPreview?.(finding) === false) return;
  const location = locateFinding(finding, load);
  if (!location) return;
  const { entry, node, findingOffset } = location;
  // A builder edits a whole TypeScript file, and a component's script block is only part of one.
  if (entry && findingOffset !== undefined && isInComponentScript(entry.absolute, entry.text, findingOffset)) return;
  const result = withSyntax(bundled, () =>
    build({ finding, node, sourceFile: entry?.sourceFile, text: entry?.text, load, comments }),
  );
  if (!result) return;
  const targets =
    result.targets ?? (entry && finding.file !== undefined ? [{ file: finding.file, edits: result.edits }] : []);
  const commentRows: Array<{ file: string; row: number }> = [];
  const changes: FixChange[] = [];
  for (const target of targets) {
    if (typeof target?.file !== 'string') return;
    const targetChanges = target.create
      ? createdFileChanges(target, load)
      : editedFileChanges({ target, finding, entry, findingOffset, result, load, comments });
    if (!targetChanges) return;
    changes.push(...targetChanges.changes);
    if (targetChanges.commentRow !== undefined) commentRows.push({ file: target.file, row: targetChanges.commentRow });
  }
  if (!changes.length || changes.every((change) => change.before === change.after)) return;
  const fix: FindingFix = {
    changes,
    ...(result.note && { note: result.note }),
    ...((result.requiresReview || result.requiresExplicitSelection) && { requiresReview: true }),
    ...(result.requiresExplicitSelection && { requiresExplicitSelection: true }),
    ...(result.sourceSnapshot && { sourceSnapshot: result.sourceSnapshot }),
    ...(result.comment && { comment: result.comment }),
  };
  for (const { file, row } of commentRows) rememberCommentRow(fix, file, row);
  applySafetyTier(finding.ruleId, fix);
  return fix;
}

// Returns undefined when the finding does not point at a usable position, and an empty location for
// file-less findings.
function locateFinding(finding: Finding, load: SiteFixLoader): FindingLocation | undefined {
  if (finding.file === undefined) return {};
  if (typeof finding.file !== 'string') return;
  const entry = load(finding.file);
  const { line, column } = finding;
  if (!entry || line === undefined || column === undefined || !(line >= 1 && line <= entry.lineStarts.length)) return;
  const findingOffset = entry.lineStarts[line - 1] + column - 1;
  if (!entry.sourceFile) return { entry, findingOffset };
  const node = nodeAtPosition(entry, findingOffset);
  if (!node) return;
  return { entry, node, findingOffset };
}

function createdFileChanges(target: FileTarget, load: SiteFixLoader): FileChanges | undefined {
  const change = createdFileChange(target, load);
  return change && { changes: [change] };
}

function editedFileChanges({
  target,
  finding,
  entry,
  findingOffset,
  result,
  load,
  comments,
}: EditedFileInput): FileChanges | undefined {
  const targetEntry = target.file === finding.file ? entry : load(target.file);
  if (!targetEntry || !Array.isArray(target.edits) || !validFix(targetEntry, target.edits)) return;
  // A builder that wrote its own comment into the edits, or asked for none, gets no generic one.
  const commented = result.comment
    ? { edits: target.edits, comment: result.comment }
    : comments && !result.omitWhyComment && entry && findingOffset !== undefined && targetEntry === entry
      ? withWhyComment({
          ruleId: finding.ruleId,
          entry,
          edits: target.edits,
          findingOffset,
          separateEdits: result.separateEdits,
        })
      : { edits: target.edits };
  const { comment, row }: { comment?: string; row?: number } = commented;
  const edits = commented.edits ?? target.edits;
  const changes: FixChange[] = [];
  for (const hunk of hunksFor(targetEntry, edits, result.separateEdits ? 0 : hunkJoinDistance)) {
    const codeAfter = withoutComment(hunk.after, comment);
    if (hunk.before.split('\n').length > maxHunkLines || codeAfter.split('\n').length > maxHunkLines) return;
    changes.push({ ...hunk, before: normalize(hunk.before), after: normalize(hunk.after) });
  }
  return { changes, commentRow: comment ? row : undefined };
}

function createdFileChange(target: FileTarget, load: SiteFixLoader): FixChange | undefined {
  if (typeof target.text !== 'string' || !target.text.trim()) return;
  const after = normalize(target.text);
  if (after.split('\n').length > maxCreatedFileLines) return;
  const existing = load(target.file);
  // An identical file is kept as a fix so applying it reports "already applied" rather than
  // vanishing.
  if (existing && normalize(existing.text) !== after) return;
  const scriptKind = scriptKinds[path.extname(target.file).toLowerCase()];
  if (scriptKind !== undefined && parseErrorCount({ absolute: path.resolve(target.file), scriptKind }, after)) return;
  return { file: target.file, line: 1, before: '', after, create: true };
}

function attachSiteFixes(findings: Finding[], options?: FixOptions): void {
  const load = createFileCache();
  const failedRules = new Set<string>();
  for (const finding of findings) {
    if (finding.fix || !builders) continue;
    let fix: FindingFix | undefined;
    try {
      fix = buildFix(finding, load, options);
    } catch {
      // A builder bug must never hide the finding itself.
      failedRules.add(finding.ruleId);
    }
    if (fix) finding.fix = fix;
  }
  for (const ruleId of [...failedRules].slice(0, maxBuilderWarnings))
    console.error(`Could not build an automatic fix for ${ruleId}.`);
  if (failedRules.size > maxBuilderWarnings)
    console.error(`Automatic fix builders failed for ${failedRules.size - maxBuilderWarnings} more rules.`);
  dropConflictingComments(findings);
}

export { attachSiteFixes, buildFix, createFileCache };
export { loadBuilders };
