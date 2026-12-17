import path from 'node:path';
import ts from 'typescript';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { fileKey } from '../../shared/system/file-key.js';
import { withoutEmitOptions } from '../cli/emit-options.js';
import type { CompilerOptions, ParsedCommandLine } from 'typescript';
import type { ScanEntry } from './source-inputs.js';

/** One scanned config with the root files it lists and, when known, the options its program is built with. */
interface OwnedEntry {
  config: string;
  scope?: string;
  excludedRoots?: ReadonlySet<string>;
  fileNames: readonly string[];
  options?: CompilerOptions;
}

/** Whether a root file can change what other files of its program see: global declarations, augmentations. */
type ChangesGlobals = (file: string) => boolean;

/** The module names a root imports other than by a relative or absolute path. */
type BareImports = (file: string) => readonly string[];

// A triple-slash reference, a global or module augmentation, a side-effect import of code (how packages such as test
// setups add globals; a stylesheet adds none) or a script without imports or exports declares something every file of
// the program sees.
const globalDeclaration =
  /^[^\S\n]*\/\/\/\s*<reference\b|\bdeclare\s+(?:global|module|namespace)\b|^[^\S\n]*import\s*['"](?![^'"]*\.(?:css|scss|sass|less|styl|pcss)['"])/m;
const moduleSyntax = /^[^\S\n]*(?:import|export)\b/m;
// A JavaScript file that requires or exports through CommonJS is a module too, such as a `jest.config.js`.
const commonJsSyntax = /\brequire\s*\(|\bmodule\.exports\b|\bexports\.[\w$]+\s*=/;
const javaScriptFile = /\.[cm]?jsx?$/i;
// These extensions always make a module, whatever the file contains.
const moduleFile = /\.[cm][jt]s$/i;
const importedModule = /(?:\bfrom\s*|\bimport\s*(?:\(\s*)?|\brequire\s*\(\s*)['"]([^'"\n]+)['"]/g;

function isModuleText(file: string, text: string): boolean {
  return moduleFile.test(file) || moduleSyntax.test(text) || (javaScriptFile.test(file) && commonJsSyntax.test(text));
}

/** Reads a root's text to tell whether it changes the globals of its program; an unreadable root counts as one. */
function globalsReader(readFile: (file: string) => string | undefined): ChangesGlobals {
  return (file) => {
    const text = readFile(file);
    return text === undefined || globalDeclaration.test(text) || !isModuleText(file, text);
  };
}

function bareImportsReader(readFile: (file: string) => string | undefined): BareImports {
  return (file) => {
    const specifiers = [...(readFile(file) ?? '').matchAll(importedModule)].map((match) => match[1]);
    return specifiers.filter((specifier) => !specifier.startsWith('.') && !path.isAbsolute(specifier));
  };
}

// Options that only locate the config itself; the rest decides how a shared file type-checks.
const configLocationOptions = ['configFile', 'configFilePath'] as const;
// Options that hold absolute paths of each package's own folder. Their signature compares what they resolve to instead.
const moduleMappingOptions = ['paths', 'pathsBasePath', 'baseUrl'] as const;
const typePackageOptions = ['types', 'typeRoots'] as const;
// The file TypeScript resolves automatic type packages from, in the config's folder.
const inferredTypesFile = '__inferred type names__.ts';

function configFolder(options: CompilerOptions): string {
  return typeof options.configFilePath === 'string' ? path.dirname(options.configFilePath) : process.cwd();
}

// The type packages a program loads, by the declaration file each resolves to. Each package folder of a pnpm workspace
// has its own `node_modules/@types`, but they link to the same installed files when the versions match.
function typePackageFiles(options: CompilerOptions): string[] {
  const names =
    options.types ??
    (ts.getEffectiveTypeRoots(options, ts.sys) ?? []).flatMap((typeRoot) => ts.sys.getDirectories(typeRoot));
  const containingFile = path.join(configFolder(options), inferredTypesFile);
  return names
    .map(
      (name) =>
        ts.resolveTypeReferenceDirective(name, containingFile, options, ts.sys).resolvedTypeReferenceDirective
          ?.resolvedFileName ?? name,
    )
    .sort();
}

function environmentSignature(options: CompilerOptions): string {
  const typing: CompilerOptions = withoutEmitOptions(options);
  for (const name of [...configLocationOptions, ...moduleMappingOptions, ...typePackageOptions]) delete typing[name];
  return JSON.stringify([
    Object.entries(typing).sort(([left], [right]) => left.localeCompare(right)),
    typePackageFiles(options),
  ]);
}

function moduleMapping(options: CompilerOptions): string {
  return JSON.stringify([options.baseUrl, options.paths && [options.pathsBasePath, options.paths]]);
}

function mapsSpecifier(options: CompilerOptions, specifier: string): boolean {
  return Object.keys(options.paths ?? {}).some((pattern) => {
    const star = pattern.indexOf('*');
    if (star < 0) return pattern === specifier;
    return specifier.startsWith(pattern.slice(0, star)) && specifier.endsWith(pattern.slice(star + 1));
  });
}

/** Resolves a module name the way one config's program does, from the file that imports it. */
type ModuleResolver = (specifier: string, file: string) => string | undefined;

function moduleResolver(options: CompilerOptions): ModuleResolver {
  const cache = ts.createModuleResolutionCache(configFolder(options), (file) => file, options);
  return (specifier, file) =>
    ts.resolveModuleName(specifier, file, options, ts.sys, cache).resolvedModule?.resolvedFileName;
}

/** Whether `config` analyzes `file`, given as the same paths the scan uses. */
type AnalyzesRoot = (config: string, file: string) => boolean;

const analyzesEveryRoot: AnalyzesRoot = () => true;

// Monorepo packages often list a sibling package's sources as their own roots (`"include": ["src",
// "../core/src"]`) so their program type-checks against them. Analyzing those roots again in every
// including program grew a scan with packages times shared files, past 30 minutes on large workspaces. The
// config whose own folder holds a root analyzes it; the others still load it for types. A root no
// config's folder holds is still analyzed by every config that lists it. So is a root whose including program types
// it differently from its owner's (other options, `@types`, module mappings or global declarations), as its findings can
// differ.
function rootOwners(
  entries: readonly OwnedEntry[],
  canonical: (file: string) => string,
  changesGlobals: ChangesGlobals = () => false,
  bareImports: BareImports = () => [],
): AnalyzesRoot {
  const owners = new Map<string, { config: string; depth: number }>();
  const byConfig = new Map<string, OwnedEntry>();
  for (const entry of entries) {
    const folder = path.resolve(entry.scope ?? path.dirname(entry.config));
    const config = canonical(entry.config);
    byConfig.set(config, entry);
    for (const file of entry.fileNames) {
      if (!isPathInsideOrEqual(folder, file) || entry.excludedRoots?.has(fileKey(file))) continue;
      const key = canonical(file);
      const owner = owners.get(key);
      // The innermost folder owns the root; between configs of one folder the first one does, as a
      // companion jsconfig only adds what its tsconfig left out.
      if (!owner || folder.length > owner.depth) owners.set(key, { config, depth: folder.length });
    }
  }
  if (!owners.size) return analyzesEveryRoot;
  const sharesEnvironment = environmentComparer(byConfig, canonical, changesGlobals, bareImports);
  return (config, file) => {
    const owner = owners.get(canonical(file));
    return !owner || owner.config === canonical(config) || !sharesEnvironment(owner.config, canonical(config));
  };
}

/**
 * Whether two configs type a file they share alike: the same type-relevant options and type packages, the same modules
 * for the names their shared roots import, and no root that only one of them lists declares globals.
 */
function environmentComparer(
  byConfig: ReadonlyMap<string, OwnedEntry>,
  canonical: (file: string) => string,
  changesGlobals: ChangesGlobals,
  bareImports: BareImports,
): (left: string, right: string) => boolean {
  const signatures = new Map<string, string | undefined>();
  const rootSets = new Map<string, Set<string>>();
  const resolvers = new Map<string, ModuleResolver>();
  const verdicts = new Map<string, boolean>();
  const signatureOf = (config: string) => {
    if (!signatures.has(config)) {
      const options = byConfig.get(config)?.options;
      signatures.set(config, options && environmentSignature(options));
    }
    return signatures.get(config);
  };
  const rootsOf = (config: string) => {
    let roots = rootSets.get(config);
    if (!roots) {
      roots = new Set(byConfig.get(config)?.fileNames.map(canonical));
      rootSets.set(config, roots);
    }
    return roots;
  };
  const addsGlobals = (config: string, other: string) =>
    (byConfig.get(config)?.fileNames ?? []).some(
      (file) => !rootsOf(other).has(canonical(file)) && changesGlobals(file),
    );
  const resolverOf = (config: string, options: CompilerOptions) => {
    let resolver = resolvers.get(config);
    if (!resolver) {
      resolver = moduleResolver(options);
      resolvers.set(config, resolver);
    }
    return resolver;
  };
  // Mappings written from each package's own folder can still send every name the shared roots import to the same
  // module. Only a name one of them maps, or any name under different base URLs, can resolve differently.
  const resolvesAlike = (left: string, right: string) => {
    const leftOptions = byConfig.get(left)?.options;
    const rightOptions = byConfig.get(right)?.options;
    if (!leftOptions || !rightOptions || moduleMapping(leftOptions) === moduleMapping(rightOptions)) return true;
    const anyName = leftOptions.baseUrl !== rightOptions.baseUrl;
    const rightRoots = rootsOf(right);
    for (const file of byConfig.get(left)?.fileNames ?? []) {
      if (!rightRoots.has(canonical(file))) continue;
      for (const specifier of bareImports(file)) {
        if (!anyName && !mapsSpecifier(leftOptions, specifier) && !mapsSpecifier(rightOptions, specifier)) continue;
        const leftModule = resolverOf(left, leftOptions)(specifier, file);
        if (leftModule !== resolverOf(right, rightOptions)(specifier, file)) return false;
      }
    }
    return true;
  };
  return (left, right) => {
    const key = `${left}\0${right}`;
    let verdict = verdicts.get(key);
    if (verdict === undefined) {
      verdict =
        signatureOf(left) === signatureOf(right) &&
        !addsGlobals(left, right) &&
        !addsGlobals(right, left) &&
        resolvesAlike(left, right);
      verdicts.set(key, verdict);
    }
    return verdict;
  };
}

// Project references visit a config under the scope of the entry that references it, so a scan with
// references keeps analyzing every root. A config that does not parse keeps them too; its visit reports why.
function entryRootOwners(
  entries: readonly ScanEntry[],
  parse: (config: string) => ParsedCommandLine | undefined,
  canonical: (file: string) => string,
  readFile: (file: string) => string | undefined,
): AnalyzesRoot {
  if (entries.length < 2) return analyzesEveryRoot;
  const owned: OwnedEntry[] = [];
  for (const entry of entries) {
    let parsed: ParsedCommandLine | undefined;
    try {
      parsed = parse(entry.config);
    } catch {
      return analyzesEveryRoot;
    }
    if (!parsed || parsed.projectReferences?.length) return analyzesEveryRoot;
    owned.push({ ...entry, fileNames: parsed.fileNames, options: parsed.options });
  }
  return rootOwners(owned, canonical, globalsReader(readFile), bareImportsReader(readFile));
}

export { entryRootOwners, rootOwners };
