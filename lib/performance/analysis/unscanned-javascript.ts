// A tsconfig without `allowJs` leaves the project's JavaScript out of its program, while the
// maintainability check still reads it. A config the scan found itself has those files checked in a
// program of their own, so a missing `allowJs` never hides code from the performance and security
// checks; a config named on the command line is scanned exactly, and a note names what it leaves out.
import path from 'node:path';
import ts from 'typescript';
import { listFiles } from '../../maintainability/cli/inputs.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { relativePosix } from '../../shared/system/posix-path.js';

// A folder scanned with configs that have `allowJs` off, and whether the JavaScript they leave out is checked.
interface LeftOutScope {
  configs: string[];
  checksLeftOut: boolean;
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
        const files = ts.sys.readDirectory(directory, javaScriptExtensions, excludes, includes, depth);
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
): { files: string[]; note: () => void } {
  const toCheck = new Set<string>();
  const notes: (() => void)[] = [];
  for (const [scope, { configs, checksLeftOut }] of scopes) {
    const exclusions = configs.map(excludedBy);
    const leftOut = listFiles(scope)
      .filter((file) => javaScript.test(file) && !toolConfig.test(file))
      .map((file) => path.resolve(scope, file))
      .filter(
        (filename) =>
          !isScanned(filename) &&
          !isVendoredMinified(filename) &&
          (!onlyFiles || onlyFiles(filename)) &&
          !exclusions.some((isExcluded) => isExcluded(filename)),
      );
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

export { excludedBy, unscannedJavaScript };
export type { LeftOutScope };
