import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { extractImplementations, generatedSource } from '../quality/duplicates.js';
import { checkDeclarativeImports } from '../quality/declarative-imports.js';
import { analyzeFunctions } from '../quality/functions.js';
import { collectEdges, exportedConstEnums } from '../architecture/architecture.js';
import { isAttributedBundle } from './source-exclusions.js';
import { checkDataAccess } from '../architecture/data-access.js';
import { checkSizeLimits } from '../quality/size-limits.js';
import { collectModuleUsage } from '../unused/module-usage.js';
import { identifierIndexOf, sourceFacts } from './source-facts.js';
import { factsKey } from './file-facts-cache.js';
import { checkUnusedBindings } from '../unused/unused-bindings.js';
import { checkStrayConsole } from '../quality/stray-console.js';
import { checkDeprecatedApis } from '../quality/deprecated-apis.js';
import { checkTypeSafetyHygiene } from '../quality/type-safety-hygiene.js';
import { checkModernSyntax } from '../quality/modern-syntax.js';
import {
  locateDiagnostic,
  remainingSyntaxFailures,
  syntaxFailureMessage,
} from '../../shared/analysis/valid-javascript.js';
import type {
  DiskFacts,
  AnalysisOptions,
  AnalyzedSource,
  FileFacts,
  SourceRead,
  UnparsableSource,
} from '../types/source-analysis.js';
import type { SourceFacts } from '../types/source-facts.js';
import type { ModuleResolver } from '../types/module-resolver.js';

const READ_CONCURRENCY = 64;

// Synchronous opens are slow on Windows; overlapping them hides most of that latency.
async function readSourceFiles(root: string, files: readonly string[]): Promise<SourceRead[]> {
  const entries = Array.from<SourceRead>({ length: files.length });
  let next = 0;
  async function worker(): Promise<void> {
    while (next < files.length) {
      const index = next++;
      const filename = path.join(root, files[index]);
      try {
        const buffer = await fs.promises.readFile(filename);
        // ts.sys.readFile owns UTF-16 detection; keep its decoding for those rare files.
        const utf16 = (buffer[0] === 0xff && buffer[1] === 0xfe) || (buffer[0] === 0xfe && buffer[1] === 0xff);
        const text = utf16 ? ts.sys.readFile(filename) : buffer.toString('utf8').replace(/^\uFEFF/, '');
        entries[index] = { text, size: buffer.length, utf16 };
      } catch {
        entries[index] = { text: undefined };
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(READ_CONCURRENCY, files.length) }, worker));
  return entries;
}

// Everything computed from one source file, as plain data so it can cross a thread boundary.
// `options.disk` is the file's byte size and whether it was UTF-16, which later steps need to treat
// it as the disk does.
function analyzeSource(
  root: string,
  file: string,
  text: string | undefined,
  resolve: ModuleResolver,
  options: AnalysisOptions = {},
): UnparsableSource | AnalyzedSource {
  const { dataAccess, limits } = options;
  if (text === undefined) throw new Error('Unable to read source: ' + file);
  const disk: DiskFacts = options.disk?.size === undefined ? { size: Buffer.byteLength(text) } : options.disk;
  const filename = path.join(root, file);
  const source = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true);
  const errors = remainingSyntaxFailures(filename, source.parseDiagnostics ?? [], locateDiagnostic, text);
  if (errors.length) {
    // One broken file, such as a deliberately invalid fixture, must not cost the report on the rest
    // of the project. Its imports are still read from the recovered tree, so the modules it uses
    // are not reported as unused.
    return {
      parseErrors: errors.map((diagnostic) => {
        const { code, start } = diagnostic;
        const { line, character } = source.getLineAndCharacterOfPosition(start ?? 0);
        const message = syntaxFailureMessage(source, diagnostic);
        return { parseError: `${file}:${line + 1}:${character + 1} ${message}`, code, line };
      }),
      usage: collectModuleUsage(source, file, resolve),
      facts: sourceFacts(source, text, disk, options),
    };
  }
  const compilerOptions = resolve.optionsFor(filename);
  const accessFindings = dataAccess ? checkDataAccess(source, file, resolve, dataAccess, compilerOptions) : [];
  const key =
    options.cacheEnvironment === undefined ? undefined : factsKey(options.cacheEnvironment, text, disk, options);
  const cached = key !== undefined && options.cachedFacts?.key === key ? options.cachedFacts.facts : undefined;
  const facts = cached ?? computeFileFacts(source, file, text, disk, options);
  const usage = collectModuleUsage(source, file, resolve);
  // Bundled output loads files by computed paths that say nothing about the project's own code.
  if (facts.generated) usage.dynamicUnresolved = [];
  return {
    generated: facts.generated,
    bundled: facts.bundled,
    duplicates: facts.duplicates,
    findings: [
      ...facts.functionFindings,
      ...accessFindings,
      ...facts.sizeFindings,
      ...checkUnusedBindings(source, file, compilerOptions ?? {}),
      ...checkStrayConsole(source, file, compilerOptions ?? {}, limits?.allowedConsoleMethods, resolve),
      ...facts.hygieneFindings,
      ...checkModernSyntax(source, file, resolve),
    ],
    edges: collectEdges(source, file, resolve, compilerOptions),
    constEnums: facts.constEnums,
    usage,
    facts: withIdentifierIndex(facts.sourceFacts, text, disk, options),
    ...(key !== undefined && !cached && { freshFacts: { key, facts } }),
  };
}

// The identifier index is as large as the file's text, so it is rebuilt from the text instead of cached.
function withIdentifierIndex(
  facts: SourceFacts,
  text: string,
  { utf16 }: DiskFacts,
  { indexIdentifiers }: AnalysisOptions,
): SourceFacts {
  return indexIdentifiers && !utf16 ? { ...facts, identifierIndex: identifierIndexOf(text) } : facts;
}

// Everything here depends only on the file's own text, its disk facts and the policy, never on how
// imports resolve, so it can be replayed from the facts cache. The order of the finding groups
// matches the report order of the uncached scan.
function computeFileFacts(
  source: ts.SourceFile,
  file: string,
  text: string,
  disk: DiskFacts,
  { limits, declarativeRules }: AnalysisOptions,
): FileFacts {
  const generated = Boolean(generatedSource(source, file));
  return {
    generated,
    bundled: isAttributedBundle(source, file),
    duplicates: extractImplementations(source, file, generated, limits?.minDuplicateNodes),
    functionFindings: analyzeFunctions(source, file, limits),
    sizeFindings: [
      ...checkDeclarativeImports(source, file, declarativeRules),
      ...checkSizeLimits(source, file, limits, generated),
    ],
    hygieneFindings: [...checkDeprecatedApis(source, file), ...checkTypeSafetyHygiene(source, file)],
    constEnums: exportedConstEnums(source),
    sourceFacts: sourceFacts(source, text, disk),
  };
}

export { readSourceFiles, analyzeSource };
