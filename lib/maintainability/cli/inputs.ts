import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { ancestorAliasOptions } from '../unused/ancestor-aliases.js';
import type {
  CompilerOptions,
  Diagnostic,
  ExtendedConfigCacheEntry,
  ModuleResolutionCache,
  ResolutionMode,
  SourceFile,
  StringLiteralLike,
} from 'typescript';
import type { MissingBaseNote, ModuleResolver, UnscannedLocation } from '../types/module-resolver.js';
import { generatedConfigHint } from '../../shared/workspaces.js';
import { coveringConfig } from '../../shared/covering-config.js';
import { missingPackageBase } from '../../performance/missing-package-base.js';
import { isPathInside } from '../../shared/system/path-inside.js';
import { toPosixPath } from '../../shared/system/posix-path.js';

// The compiler settings that apply to one folder, with the caches that make resolving under them
// cheap.
interface ResolutionSettings {
  options: CompilerOptions;
  cache: ModuleResolutionCache;
  formats: Map<string, ResolutionMode>;
}

const implementation = /(?<!\.d)\.[cm]?[jt]sx?$/i;
const installedPackage = /(?:^|[\\/])node_modules[\\/]/;

const relativeSpecifier = /^\.\.?\//;
// The resolver follows these extensions, so a relative import with one of them, or with none, names a module.
const moduleExtension = /\.[cm]?[jt]sx?$/i;

// `./shader.glsl` names a file a bundler loads, which the TypeScript resolver never follows. When the file exists,
// the import names that file and no project module.
function namesExistingNonModule(root: string, specifier: string, containingFile: string): boolean {
  if (!relativeSpecifier.test(specifier) || !path.extname(specifier) || moduleExtension.test(specifier)) return false;
  const target = path.resolve(path.dirname(containingFile), specifier);
  if (!isPathInside(root, target)) return false;
  // Do not follow a link out of the scan or treat an inaccessible target as evidence.
  let current = root;
  try {
    for (const segment of path.relative(root, target).split(path.sep)) {
      current = path.join(current, segment);
      const entry = fs.lstatSync(current, { throwIfNoEntry: false });
      if (!entry || entry.isSymbolicLink()) return false;
      if (current === target) return entry.isFile();
    }
  } catch {
    return false;
  }
  return false;
}

// Workers and declarations can encounter the same base, so report it once per scan.
function createMissingBaseReporter() {
  const notedBases = new Set<string>();
  return ({ base, message }: MissingBaseNote): void => {
    if (notedBases.has(base)) return;
    notedBases.add(base);
    console.error(message);
  };
}

function missingBaseNote(diagnostic: Diagnostic, base: string): MissingBaseNote {
  const message = ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n');
  let location = '';
  if (diagnostic.file && diagnostic.start !== undefined) {
    const { line, character } = diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start);
    location = diagnostic.file.fileName + '(' + (line + 1) + ',' + (character + 1) + ') ';
  }
  return {
    base,
    message:
      `Note: ${location}${message} Checked with this config's own settings until it is installed. ${generatedConfigHint(base)}`.trimEnd(),
  };
}

// `declarationFiles` are .d.ts files that are never import targets but still resolve their own
// imports.
function createResolver(
  root: string,
  fileSet: Iterable<string>,
  declarationFiles: readonly string[] = [],
  reportMissingBase = createMissingBaseReporter(),
): ModuleResolver {
  const directory = path.resolve(root);
  const canonical = ts.sys.useCaseSensitiveFileNames
    ? (value: string) => value
    : (value: string) => value.toLowerCase();
  const indexed = new Map<string, string>();
  for (const file of fileSet) {
    if (!implementation.test(file)) continue;
    const absolute = path.resolve(directory, file);
    const relative = path.relative(directory, absolute);
    if (relative && relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative)) {
      indexed.set(canonical(absolute), toPosixPath(relative));
    }
  }
  const containers = new Set(declarationFiles.map((file) => canonical(path.resolve(directory, file))));
  const settingsByFolder = new Map<string, ResolutionSettings>();
  const extendedConfigs = new Map<string, ExtendedConfigCacheEntry>();
  // Many files probe the same candidate paths, such as one package.json per dependency lookup.
  function memoized<Result>(probe: (value: string) => Result): (value: string) => Result {
    const known = new Map<string, { value: Result }>();
    return (value) => {
      const cached = known.get(value);
      if (cached !== undefined) return cached.value;
      const result = probe(value);
      known.set(value, { value: result });
      return result;
    };
  }
  const readJsonFile = memoized((file: string) => ts.sys.readFile(file));
  // Multiple importers can resolve to the same external file. Check its physical target once
  // per resolver, even when it is not a workspace link. A failed realpath is still retried.
  const linkedSource = memoized((file: string) => {
    const relative = path.relative(fs.realpathSync.native(directory), fs.realpathSync.native(file));
    return indexed.get(canonical(path.resolve(directory, relative)));
  });
  const host = {
    ...ts.sys,
    readFile: (file: string) => (path.basename(file) === 'package.json' ? readJsonFile(file) : undefined),
    directoryExists: memoized(ts.sys.directoryExists),
    fileExists: memoized(ts.sys.fileExists),
    realpath: ts.sys.realpath ? memoized(ts.sys.realpath) : undefined,
  };
  // Parsing compiler settings needs extends resolution; source discovery has already enumerated
  // inputs.
  const configHost = {
    ...host,
    readFile: (file: string) => (/\.jsonc?$/i.test(file) ? readJsonFile(file) : undefined),
    readDirectory: () => [],
  };
  // A solution config delegates resolution to its referenced projects. Keep
  // the association per file because two configs can share the same folder.
  const referenced = new Map<string, ResolutionSettings>();
  function indexReferences(references: readonly ts.ProjectReference[]) {
    for (const reference of references) {
      const config = ts.resolveProjectReferencePath(reference);
      if (!isPathInside(directory, config)) continue;
      const loaded = ts.readConfigFile(config, configHost.readFile);
      if (loaded.error) continue;
      const folder = path.dirname(config);
      const parsed = ts.parseJsonConfigFileContent(
        loaded.config,
        { ...configHost, readDirectory: ts.sys.readDirectory },
        folder,
        undefined,
        config,
        undefined,
        undefined,
        extendedConfigs,
      );
      const options = parsed.options;
      const context = {
        options,
        cache: ts.createModuleResolutionCache(folder, canonical, options),
        formats: new Map(),
      };
      for (const name of parsed.fileNames) {
        const key = canonical(path.resolve(name));
        if (indexed.has(key) && !referenced.has(key)) referenced.set(key, context);
      }
    }
  }
  function settings(folder: string): ResolutionSettings {
    const known = settingsByFolder.get(folder);
    if (known) return known;
    const parent = path.dirname(folder);
    const isRoot = canonical(folder) === canonical(directory) || parent === folder;
    // A scanned folder inside a package resolves its aliases with the ancestor config that covers
    // it.
    const config =
      ['tsconfig.json', 'jsconfig.json']
        .map((name) => path.join(folder, name))
        .find((filePath) => host.fileExists(filePath)) ?? (isRoot ? coveringConfig(directory) : undefined);
    let context: ResolutionSettings;
    if (config || isRoot) {
      let options: CompilerOptions = {
        module: ts.ModuleKind.ESNext,
        moduleResolution: ts.ModuleResolutionKind.Bundler,
        allowJs: true,
      };
      if (config) {
        const configFile = toPosixPath(config);
        const loaded = ts.readConfigFile(configFile, configHost.readFile);
        const parsed = loaded.error
          ? undefined
          : ts.parseJsonConfigFileContent(
              loaded.config,
              configHost,
              toPosixPath(path.dirname(config)),
              undefined,
              configFile,
              undefined,
              undefined,
              extendedConfigs,
            );
        // A base config from a package is missing until dependencies are installed; its workspace
        // imports would not resolve either, so scan with the local settings instead of failing.
        const configErrors = parsed ? parsed.errors : loaded.error ? [loaded.error] : [];
        let error: Diagnostic | undefined;
        for (const diagnostic of configErrors) {
          const base = missingPackageBase(diagnostic);
          if (base !== undefined) reportMissingBase(missingBaseNote(diagnostic, base));
          else if (diagnostic.code !== 18002 && diagnostic.code !== 18003) error ??= diagnostic;
        }
        if (error)
          throw new Error(
            'Invalid compiler configuration ' + config + ': ' + ts.flattenDiagnosticMessageText(error.messageText, ' '),
          );
        options = parsed?.options ?? options;
        if (parsed?.projectReferences && Array.isArray(loaded.config.files) && loaded.config.files.length === 0)
          indexReferences(parsed.projectReferences);
      }
      if (isRoot && !options.paths) options = { ...options, ...ancestorAliasOptions(directory) };
      context = { options, cache: ts.createModuleResolutionCache(folder, canonical, options), formats: new Map() };
    } else {
      context = settings(path.dirname(folder));
    }
    settingsByFolder.set(folder, context);
    return context;
  }
  function fileSettings(filename: string) {
    const defaults = settings(path.dirname(filename));
    return referenced.get(canonical(filename)) ?? defaults;
  }
  function resolve(
    specifier: string,
    containingFileAbsolute: string,
    usageNode?: StringLiteralLike,
    onUnscannedTarget?: (location: UnscannedLocation) => void,
  ): string | undefined {
    const filename = path.resolve(containingFileAbsolute);
    if (!indexed.has(canonical(filename)) && !containers.has(canonical(filename))) return;
    const { options, cache, formats } = fileSettings(filename);
    if (!formats.has(filename)) {
      formats.set(filename, ts.getImpliedNodeFormatForFile(filename, cache.getPackageJsonInfoCache(), host, options));
    }
    let mode = formats.get(filename);
    if (usageNode) {
      let source: SourceFile & { impliedNodeFormat?: ResolutionMode } = usageNode.getSourceFile();
      if (source.impliedNodeFormat !== mode) {
        source = Object.create(source);
        source.impliedNodeFormat = mode;
      }
      mode = ts.getModeForUsageLocation(source, usageNode, options);
    }
    const resolved = ts.resolveModuleName(specifier, filename, options, host, cache, undefined, mode).resolvedModule;
    if (resolved) {
      let local = indexed.get(canonical(path.resolve(resolved.resolvedFileName)));
      if (!local) {
        try {
          local = linkedSource(resolved.resolvedFileName);
        } catch {
          // Missing symlink target stays unindexed.
        }
      }
      // A file that exists but is not scanned (a package, a declaration file, a configured exclusion) is
      // not a missing import.
      if (!local) onUnscannedTarget?.(installedPackage.test(resolved.resolvedFileName) ? 'package' : 'project');
      return local;
    }
    if (onUnscannedTarget && namesExistingNonModule(directory, specifier, filename)) onUnscannedTarget('project');
  }
  resolve.optionsFor = (filename: string) => {
    const absolute = path.resolve(filename);
    if (indexed.has(canonical(absolute))) return fileSettings(absolute).options;
  };
  return resolve;
}

export { createMissingBaseReporter, createResolver };
