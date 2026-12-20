// A tsconfig without `allowJs` leaves the project's JavaScript out of its program, while the
// maintainability check still reads it. A config the scan found itself has those files checked in a
// program of their own, so a missing `allowJs` never hides code from the performance and security
// checks; a config named on the command line is scanned exactly, and a note names what it leaves out.
import path from 'node:path';
import ts from 'typescript';
import { listFiles } from '../../shared/system/project-files.js';
import { workspaceFileInventory } from '../../shared/workspaces.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { relativePosix } from '../../shared/system/posix-path.js';
import { configDirectoryReader } from '../probe-caches.js';

// A folder scanned with configs that have `allowJs` off, and whether the JavaScript they leave out is checked.
interface LeftOutScope {
  configs: string[];
  checksLeftOut: boolean;
}

// The JS fallback and the standalone reliability sweep use the same file selection. Keep complete
// lists only for folders visited by both sweeps. Package-specific lists still apply their own
// directory and symlink checks, but can share the raw Git listing of a whole-workspace sweep.
function sourceSweepFiles(scopes: ReadonlyMap<string, LeftOutScope>, roots: ReadonlySet<string>) {
  const [workspace] = roots;
  if (!workspace || !scopes.size) return listFiles;
  const shareListing =
    roots.size === 1 && scopes.size > 1 && [...scopes.keys()].every((scope) => isPathInsideOrEqual(workspace, scope));
  const inventory = workspaceFileInventory(workspace, shareListing);
  const listed = new Map<string, readonly string[]>();
  return (directory: string) => {
    const previous = listed.get(directory);
    if (previous) return previous;
    const files = inventory(directory);
    if (scopes.has(directory) && roots.has(directory)) listed.set(directory, files);
    return files;
  };
}

const javaScript = /\.[cm]?jsx?$/i;
const javaScriptExtensions = ['.js', '.jsx', '.cjs', '.mjs'];
// Tool configs such as eslint.config.js or .prettierrc.cjs are rarely in a tsconfig and hold no
// application code.
const toolConfig = /(?:^|\/)(?:[^/]*\.config|\.[^/]*rc)\.[cm]?js$/i;
const shownExamples = 3;
const notedScopes = new Set<string>();
const canonical = (filename: string): string => {
  const resolved = path.resolve(filename);
  return ts.sys.useCaseSensitiveFileNames ? resolved : resolved.toLowerCase();
};

// A config's include often names only its TypeScript. Resolve the author's excludes through an
// extending config, then collect raw JavaScript matches before TypeScript drops same-stem siblings.
function excludedBy(config: string): (filename: string) => boolean {
  const folder = path.dirname(config);
  const read = configDirectoryReader();
  const kept = new Set<string>();
  ts.parseJsonConfigFileContent(
    {
      extends: './' + path.basename(config),
      files: [],
      include: javaScriptExtensions.map((extension) => `**/*${extension}`),
      compilerOptions: { allowJs: true },
    },
    {
      ...ts.sys,
      readDirectory(directory, _extensions, excludes, includes, depth) {
        const files = read(directory, javaScriptExtensions, excludes, includes, depth);
        for (const file of files) kept.add(canonical(file));
        return files;
      },
    },
    folder,
    undefined,
    path.join(folder, 'loadwise-left-out.json'),
  );
  return (filename) => isPathInsideOrEqual(folder, filename) && !kept.has(canonical(filename));
}

// `isScanned` takes an absolute file name; `onlyFiles` limits the scan to changed or not ignored files.
// Returns the absolute names to check, and a note to print once they are checked.
function unscannedJavaScript(
  scopes: ReadonlyMap<string, LeftOutScope>,
  isScanned: (filename: string) => boolean,
  onlyFiles?: (filename: string) => boolean,
  filesIn: (directory: string) => readonly string[] = listFiles,
): { files: string[]; note: () => void } {
  const toCheck = new Set<string>();
  const notes: (() => void)[] = [];
  for (const [scope, { configs, checksLeftOut }] of scopes) {
    // Listed names are relative to the scanned folder, so a `vendor/` above the project does not count.
    const candidates = filesIn(scope)
      .filter((file) => javaScript.test(file) && !toolConfig.test(file) && !isVendoredMinified(file))
      .map((file) => path.resolve(scope, file))
      .filter((filename) => !isScanned(filename) && (!onlyFiles || onlyFiles(filename)));
    // Resolving inherited excludes walks the config's tree. TypeScript-only scopes need no walk.
    if (!candidates.length) continue;
    const exclusions = configs.map(excludedBy);
    const leftOut = candidates.filter((filename) => !exclusions.some((isExcluded) => isExcluded(filename)));
    if (checksLeftOut) leftOut.forEach((filename) => toCheck.add(filename));
    notes.push(() => noteLeftOutJavaScript(scope, leftOut, checksLeftOut));
  }
  return { files: [...toCheck], note: () => notes.forEach((note) => note()) };
}

function noteLeftOutJavaScript(scope: string, filenames: readonly string[], checked: boolean): void {
  // Watch mode scans repeatedly, so each note prints once per process.
  const key = `${scope}\0${checked}`;
  if (!filenames.length || notedScopes.has(key)) return;
  notedScopes.add(key);
  const relative = filenames.map((filename) => relativePosix(scope, filename));
  const folder = relativePosix(process.cwd(), scope) || '.';
  const examples = relative.slice(0, shownExamples).join(', ') + (relative.length > shownExamples ? ', ...' : '');
  const files = `${filenames.length} JavaScript file(s) (${examples})`;
  console.error(
    checked
      ? `Note: the project config in ${folder} does not set "allowJs", so ${files} were checked with standalone ` +
          'settings (ES2022, NodeNext). Set "allowJs": true or add a jsconfig.json beside the tsconfig.json to ' +
          "check them with the project's settings."
      : `Note: the performance and security checks skip ${files} in ${folder} because the project config does not ` +
          'set "allowJs". Set "allowJs": true or add a jsconfig.json beside the tsconfig.json to check them.',
  );
}

export { excludedBy, sourceSweepFiles, unscannedJavaScript };
export type { LeftOutScope };
