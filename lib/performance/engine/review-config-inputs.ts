import path from 'node:path';
import ts from 'typescript';
import { isSourceInput } from '../../shared/system/source-input.js';
import { readBoundedFixText } from '../../shared/fix/read-fix-text.js';
import type { DirectoryEntries } from '../../shared/fix/fix-project-membership.js';

const configByteLimit = 1024 * 1024;
const noInputs = 18003;

interface BoundedMatcher {
  matchFiles(
    root: string,
    extensions: readonly string[] | undefined,
    excludes: readonly string[] | undefined,
    includes: readonly string[] | undefined,
    caseSensitive: boolean,
    currentDirectory: string,
    depth: number | undefined,
    getEntries: (directory: string) => DirectoryEntries,
    realpath: (file: string) => string,
  ): string[];
}

function exposesMatcher(compiler: typeof ts): compiler is typeof ts & BoundedMatcher {
  return 'matchFiles' in compiler && typeof compiler.matchFiles === 'function';
}

// Re-read config via the compiler's resolver, including arbitrarily named inherited configs.
// Directory reads see the already bounded, first-party inventory rather than walking the disk.
function configInputs(
  config: string,
  directories: ReadonlyMap<string, DirectoryEntries>,
  expectedSources: ReadonlySet<string>,
): ReadonlyMap<string, string> | undefined {
  if (!exposesMatcher(ts)) return;
  const matcher = ts;
  const reads = new Map<string, string>();
  let remaining = configByteLimit;
  let failed = false;
  const allowed = (file: string) =>
    directories.get(path.resolve(path.dirname(file)))?.files.includes(path.basename(file));
  function readFile(file: string): string | undefined {
    const filename = path.resolve(file);
    if (!allowed(filename)) return;
    const previous = reads.get(filename);
    if (previous !== undefined) return previous;
    const text = readBoundedFixText(filename, remaining);
    if (text === undefined) return;
    remaining -= Buffer.byteLength(text);
    reads.set(filename, text);
    return text;
  }
  try {
    const parsed = ts.getParsedCommandLineOfConfigFile(
      config,
      {},
      {
        ...ts.sys,
        fileExists: (file) => Boolean(allowed(file)),
        directoryExists: (directory) => directories.has(path.resolve(directory)),
        readFile,
        readDirectory: (root, extensions, excludes, includes, depth) =>
          matcher.matchFiles(
            root,
            extensions,
            excludes,
            includes,
            ts.sys.useCaseSensitiveFileNames,
            path.dirname(config),
            depth,
            (directory) => directories.get(path.resolve(directory)) ?? { files: [], directories: [] },
            (file) => path.resolve(file),
          ),
        onUnRecoverableConfigFileDiagnostic() {
          failed = true;
        },
      },
    );
    if (!parsed || failed || parsed.projectReferences?.length || parsed.errors.some(({ code }) => code !== noInputs))
      return;
    // The live config cannot broaden the source set beyond the compiler snapshot.
    if (parsed.fileNames.some((file) => isSourceInput(file) && !expectedSources.has(path.resolve(file)))) return;
    if (reads.has(path.resolve(config))) return reads;
  } catch {
    // An incomplete read set cannot justify a reviewed edit.
  }
}

export { configInputs };
