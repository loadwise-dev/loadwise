// Whether a project has anything the accessibility checker reads. A backend-only repository skips it, so the default
// checker set costs nothing there.
import { AsyncLocalStorage } from 'node:async_hooks';
import path from 'node:path';
import { listFiles, someProjectFile } from '../shared/system/project-files.js';
import type { GitEntrySource } from '../shared/types/git-entry-source.js';
import type { SkippedFile } from '../shared/types.js';
import { isRecord } from '../shared/system/is-record.js';
import { discoverWorkspaces } from '../shared/workspaces.js';
import { jinjaHtmlFile } from './jinja-template.js';
import { parseJsonFile } from '../shared/system/read-json.js';

const markupSuffixes = new Set(['html', 'htm', 'vue', 'svelte', 'astro']);

function isMarkupFile(filename: string): boolean {
  return markupSuffixes.has(path.extname(filename).slice(1).toLowerCase()) || jinjaHtmlFile.test(filename);
}
const frontendPackages: ReadonlySet<string> = new Set([
  'react',
  'react-dom',
  'preact',
  'vue',
  'nuxt',
  'svelte',
  '@sveltejs/kit',
  '@angular/core',
  'solid-js',
  'next',
  'astro',
  '@remix-run/react',
  'lit',
]);
const dependencyFields = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];

function mayDependOnFrontendPackage(manifestFile: string): boolean {
  let manifest: unknown;
  try {
    manifest = parseJsonFile(manifestFile);
  } catch {
    // Unreadable dependencies cannot establish that accessibility is inapplicable.
    return true;
  }
  if (!isRecord(manifest)) return true;
  return dependencyFields.some((field) => {
    const dependencies = manifest[field];
    return isRecord(dependencies) && Object.keys(dependencies).some((name) => frontendPackages.has(name));
  });
}

// Generated reports and build output hold HTML that nobody edits: coverage and test reports, rendered docs, bundles.
// Unlike the shared build-output rule, these names are excluded at any depth: no source folder is called that.
const generatedFolders: ReadonlySet<string> = new Set([
  'coverage',
  'htmlcov',
  '_build',
  'storybook-static',
  'playwright-report',
  'test-results',
  '.svelte-kit',
]);
// These also name source folders (`apps/site`, `src/out`), so they count only at the root, where mkdocs and Next export
// write. `dist` and `build` are left to listFiles, which skips them at the root and beside a manifest.
const rootGeneratedFolders: ReadonlySet<string> = new Set(['site', 'out']);

/** True for a path (relative, with `/` separators) inside a generated or report folder. */
function isGeneratedPath(relativePath: string, subtree = false): boolean {
  const segments = relativePath.split('/');
  const folders = subtree ? segments : segments.slice(0, -1);
  if (rootGeneratedFolders.has(folders[0] ?? '')) return true;
  return folders.some((segment) => generatedFolders.has(segment));
}

interface FrontendInventory {
  files: readonly string[];
  skippedFiles: readonly SkippedFile[];
}

const listings = new AsyncLocalStorage<Map<string, FrontendInventory>>();

/** Detection and markup analysis share one inventory per scan, including when checks overlap in an editor. */
function withFrontendListings<Result>(scan: () => Result): Result {
  return listings.run(new Map(), scan);
}

function listFrontendCandidateFiles(root: string, gitEntries?: GitEntrySource): FrontendInventory {
  const resolved = path.resolve(root);
  const listingByRoot = listings.getStore();
  const known = listingByRoot?.get(resolved);
  if (known) return known;
  const skippedFiles: SkippedFile[] = [];
  const files = listFiles(resolved, [], isGeneratedPath, gitEntries, { skippedLink: false, skippedFiles });
  const inventory = { files, skippedFiles };
  listingByRoot?.set(resolved, inventory);
  return inventory;
}

/** Vue and Svelte components, any index.html and SvelteKit's src/app.html. */
function isPerfMarkupFile(file: string): boolean {
  const extension = path.extname(file).toLowerCase();
  if (extension === '.vue' || extension === '.svelte') return true;
  const name = path.basename(file).toLowerCase();
  return name === 'index.html' || (name === 'app.html' && path.basename(path.dirname(path.resolve(file))) === 'src');
}

function mayHavePerfMarkup(root: string, gitEntries?: GitEntrySource): boolean {
  try {
    const { files, skippedFiles } = listFrontendCandidateFiles(root, gitEntries);
    return skippedFiles.length > 0 || files.some((file) => isPerfMarkupFile(path.resolve(root, file)));
  } catch {
    // The markup pass reports incomplete inventory coverage if listing still fails.
    return true;
  }
}

function isFrontendCandidate(root: string, file: string): boolean {
  return (
    /\.[jt]sx$/i.test(file) ||
    isMarkupFile(file) ||
    (path.posix.basename(file) === 'package.json' && mayDependOnFrontendPackage(path.join(root, file)))
  );
}

/** True when the folder, or any workspace package under it, has JSX, HTML, Vue or Svelte files or a frontend dependency. */
function hasFrontendSources(directory: string): boolean {
  const resolved = path.resolve(directory);
  const { files, skippedFiles } = listFrontendCandidateFiles(resolved);
  return skippedFiles.length > 0 || files.some((file) => isFrontendCandidate(resolved, file));
}

// The parent only decides whether to launch a checker. The child builds its own full markup
// inventory, so avoid collecting, sorting or retaining that inventory here between checks.
function probeFrontend(root: string): boolean {
  const coverage = { skippedLink: false, skippedFiles: [] };
  const found = someProjectFile(root, (file) => isFrontendCandidate(root, file), isGeneratedPath, coverage);
  return found || coverage.skippedFiles.length > 0;
}

function hasFrontendSourcesInWorkspaces(directory: string, selectors: readonly string[]): boolean {
  if (!selectors.length) return probeFrontend(directory);
  try {
    const { packages, withoutConfig } = discoverWorkspaces(directory, selectors);
    return [...packages, ...withoutConfig].some((workspace) => probeFrontend(workspace.directory));
  } catch {
    // An unmatched selector is reported by the checker itself.
    return true;
  }
}

export {
  hasFrontendSources,
  hasFrontendSourcesInWorkspaces,
  markupSuffixes,
  isMarkupFile,
  isPerfMarkupFile,
  mayHavePerfMarkup,
  listFrontendCandidateFiles,
  withFrontendListings,
};
