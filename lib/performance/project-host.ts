// The TypeScript compiler host, file probes and config diagnostics a scan builds its programs from.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { scanEntries } from './analysis/source-inputs.js';
import { isSourceInput } from '../shared/system/source-input.js';
import { canonicalFileName, configDirectoryReader, maximumCachedCharacters } from './probe-caches.js';
import { generatedConfigHint } from '../shared/workspaces.js';
import { missingPackageBase } from '../shared/covering-config.js';
import * as components from '../shared/analysis/component-scripts.js';
import { noteOnce } from '../shared/reporting/coverage-notes.js';
import { resolveWorkspaceSources, type WorkspaceEntryFinder } from './workspace-sources.js';
import type { SharedLibs } from './shared-libs.js';
import type { CompilerOptions, Diagnostic, ParsedCommandLine } from 'typescript';

// The file-system probes a scan caches; they replace the compiler host's own.
interface HostProbes {
  fileExists(filename: string): boolean;
  directoryExists(directory: string): boolean;
  readFile(filename: string): string | undefined;
}

const compilerLibDirectory = path.dirname(fileURLToPath(import.meta.resolve('typescript')));
const bundledLibPattern = /^lib(?:\.[\w.-]+)?\.d\.ts$/;
const docMode = ts.JSDocParsingMode.ParseForTypeErrors;
const noInputsCode = 18003;
const emptyFilesListCode = 18002;

const preReadConcurrency = 32;

// Reads the project's source files concurrently before synchronous TypeScript program creation so
// disk IO does not serialize across thousands of files.
async function preReadSources({
  project,
  files = [],
  onlyFiles,
}: {
  project?: string | string[];
  files?: readonly string[];
  onlyFiles?: (filename: string) => boolean;
}): Promise<Map<string, string | undefined>> {
  const candidates = new Map<string, string>();
  const addCandidate = (filename: string) => {
    if (!isSourceInput(filename)) return;
    const resolved = path.resolve(filename);
    // A filtered file can still supply types through the compiler host's on-demand reads.
    if (onlyFiles && !onlyFiles(resolved)) return;
    const canonical = canonicalFileName(resolved);
    if (!candidates.has(canonical)) candidates.set(canonical, resolved);
  };
  if (files.length) {
    for (const file of files) addCandidate(file);
  } else {
    try {
      for (const { config } of scanEntries(project)) {
        const parsed = ts.getParsedCommandLineOfConfigFile(
          config,
          {},
          { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
        );
        for (const file of parsed?.fileNames ?? []) addCandidate(file);
      }
    } catch {
      // Invalid or missing configs are surfaced by analyzeSources with its full error context.
    }
  }
  const entries = [...candidates.entries()];
  const result = new Map<string, string | undefined>();
  let totalCharacters = 0;
  let index = 0;
  const worker = async () => {
    while (index < entries.length) {
      const [canonical, resolved] = entries[index++];
      if (totalCharacters >= maximumCachedCharacters) break;
      try {
        const text = await fs.promises.readFile(resolved, 'utf8');
        if (totalCharacters + text.length <= maximumCachedCharacters) {
          totalCharacters += text.length;
          result.set(canonical, text);
        }
      } catch {
        // Unreadable files fall back to synchronous ts.sys.readFile.
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(preReadConcurrency, entries.length) }, worker));
  return result;
}

function createHost(
  settings: CompilerOptions,
  sharedLibs: SharedLibs | undefined,
  probes: HostProbes,
  workspacePackages: ReadonlyMap<string, string> | undefined,
  findWorkspaceEntry: WorkspaceEntryFinder,
) {
  const host = ts.createCompilerHost(settings);
  Object.assign(host, probes);
  host.jsDocParsingMode = docMode;
  if (workspacePackages?.size) resolveWorkspaceSources(host, settings, workspacePackages, findWorkspaceEntry);
  if (!sharedLibs) return host;
  const loadSource = host.getSourceFile;
  host.getSourceFile = (filename, languageOptions, onError, forceNew) => {
    const isBundledLib =
      bundledLibPattern.test(path.basename(filename)) && path.dirname(path.resolve(filename)) === compilerLibDirectory;
    const isPackageDeclaration =
      filename.endsWith('.d.ts') && (filename.includes('/node_modules/') || filename.includes('\\node_modules\\'));
    if (!forceNew && (isBundledLib || isPackageDeclaration)) {
      let snapshot = sharedLibs.snapshots.get(filename);
      if (!snapshot) {
        const contents = host.readFile(filename);
        if (contents !== undefined) {
          snapshot = ts.ScriptSnapshot.fromString(contents);
          sharedLibs.snapshots.set(filename, snapshot);
        }
      }
      if (snapshot) {
        // The registry separates ASTs by compiler settings and module format, bounded to the most
        // recent settings keys so large monorepos do not retain every bucket.
        return sharedLibs.acquire(filename, settings, snapshot, languageOptions);
      }
    }
    return loadSource(filename, languageOptions, onError, forceNew);
  };
  return host;
}

function withDiagnosticLocation(diagnostic: Diagnostic, message: string): string {
  if (!diagnostic.file || diagnostic.start === undefined) return message;
  const { line, character } = diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start);
  return diagnostic.file.fileName + '(' + (line + 1) + ',' + (character + 1) + ') ' + message;
}

function diagnosticText(diagnostic: Diagnostic): string {
  return withDiagnosticLocation(diagnostic, ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n'));
}

// Projects written for TypeScript 5 keep options the bundled compiler deprecates; analysis is
// unaffected.
const analysisOptions: CompilerOptions = { noEmit: true, ignoreDeprecations: '6.0' };

// A `types` entry that is not installed leaves only those globals unresolved; any other option
// error is fatal.
const missingTypeLibraryCode = 2688;

// Every program of a monorepo usually names the same missing libraries, so each distinct note prints once.
function reportMissingTypeLibraries(diagnostics: readonly Diagnostic[]) {
  const names = diagnostics.map((diagnostic) => /'([^']+)'/.exec(diagnosticText(diagnostic))?.[1]);
  const note = `Note: type libraries not installed (${names.filter(Boolean).join(', ')}); analysis continued without them.`;
  noteOnce(note, note);
}

function parseProjectConfig(filename: string, probes: HostProbes): ParsedCommandLine | undefined {
  return ts.getParsedCommandLineOfConfigFile(
    filename,
    {},
    {
      ...ts.sys,
      readDirectory: configDirectoryReader(),
      ...probes,
      onUnRecoverableConfigFileDiagnostic(diagnostic) {
        throw new Error(diagnosticText(diagnostic));
      },
    },
    undefined,
    undefined,
    components.componentExtensions,
  );
}

function uninstalledBaseConfigs(parsed: ParsedCommandLine): Diagnostic[] {
  return parsed.errors.filter((diagnostic) => missingPackageBase(diagnostic) !== undefined);
}
// Config errors that stop a scan. A config that lists no inputs is fine when the final source count decides it:
// `checkJs` turns JavaScript on when `allowJs` is unset, and a discovered config that leaves the JavaScript out
// still has that JavaScript checked.
function blockingConfigErrors(
  parsed: ParsedCommandLine,
  missingBases: readonly Diagnostic[],
  { allowNoSourceFiles, allowsJs, explicit }: { allowNoSourceFiles?: boolean; allowsJs?: boolean; explicit?: boolean },
): Diagnostic[] {
  const toleratesNoInputs = allowNoSourceFiles || (!allowsJs && !explicit);
  return parsed.errors.filter((diagnostic) => {
    if (missingBases.includes(diagnostic)) return false;
    if (diagnostic.code === noInputsCode) return !toleratesNoInputs;
    if (diagnostic.code === emptyFilesListCode) return !allowNoSourceFiles;
    return true;
  });
}

// Referenced projects usually share their bases, so each missing base is noted once.
function noteMissingBases(
  missingBases: readonly Diagnostic[],
  notedBases: Set<string>,
  parsed: ParsedCommandLine,
  compilerOptions: CompilerOptions,
): void {
  for (const diagnostic of missingBases) {
    const base = missingPackageBase(diagnostic);
    if (base === undefined || notedBases.has(base)) continue;
    notedBases.add(base);
    console.error(
      `Note: ${diagnosticText(diagnostic)} Checked with this config's own settings${compilerOptions !== parsed.options ? ' and JSX enabled' : ''} until it is installed. ${generatedConfigHint(base)}`.trimEnd(),
    );
  }
}

export {
  analysisOptions,
  blockingConfigErrors,
  createHost,
  diagnosticText,
  docMode,
  missingTypeLibraryCode,
  noteMissingBases,
  parseProjectConfig,
  preReadSources,
  reportMissingTypeLibraries,
  uninstalledBaseConfigs,
  withDiagnosticLocation,
};
export type { HostProbes };
