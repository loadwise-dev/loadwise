import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import {
  accessibilityAnalyzer,
  analysisOptions,
  analyzeProgram,
  reliabilityAnalyzers,
} from '../../lib/performance/projects.js';
import { ensureLoaded } from '../../lib/performance/sql/pg-parser.js';
import { packagePath } from '../../lib/shared/package-root.js';

const casesDirectory = packagePath('bench/recall/cases');
// The labelled source cases of the checkers that share the watch's Program.
const watchedCase = /^detection-(?:backend|collections|frontend|rel)-?/;
const libDirectory = path.dirname(ts.getDefaultLibFilePath({}));
const libSources = new Map<string, ts.SourceFile | undefined>();

// The cases share the compiler's lib files, which are parsed once instead of once per case.
function cachingHost(options: ts.CompilerOptions): ts.CompilerHost {
  const host = ts.createCompilerHost(options);
  const getSourceFile = host.getSourceFile;
  host.getSourceFile = (filename, languageVersion, ...rest) => {
    if (path.dirname(path.resolve(filename)) !== libDirectory) return getSourceFile(filename, languageVersion, ...rest);
    const key = JSON.stringify([filename, languageVersion]);
    if (!libSources.has(key)) libSources.set(key, getSourceFile(filename, languageVersion, ...rest));
    return libSources.get(key);
  };
  return host;
}

test('analyzing a program again, or a new program that reuses its files, reports the same findings', async () => {
  await ensureLoaded();
  const analyzers = [...reliabilityAnalyzers, accessibilityAnalyzer];
  const cases = fs
    .readdirSync(casesDirectory)
    .filter((name) => watchedCase.test(name) && fs.existsSync(path.join(casesDirectory, name, 'tsconfig.json')));
  assert.ok(cases.length > 20, 'the recall cases are present');
  let checked = 0;
  for (const name of cases) {
    const config = path.join(casesDirectory, name, 'tsconfig.json');
    const parsed = ts.getParsedCommandLineOfConfigFile(
      config,
      {},
      { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
    );
    if (!parsed?.fileNames.length) continue;
    const options = { ...parsed.options, ...analysisOptions };
    const program = ts.createProgram(parsed.fileNames, options, cachingHost(options));
    const scan = (current: ts.Program) =>
      JSON.stringify(analyzeProgram({ program: current, analyzers, skippedFiles: [] }));
    const first = scan(program);
    // A policy change in watch mode analyses the same Program object again.
    assert.equal(scan(program), first, name + ': same program');
    // An edit elsewhere creates a new Program that keeps every unchanged SourceFile.
    const reused = ts.createProgram(parsed.fileNames, options, cachingHost(options), program);
    assert.equal(scan(reused), first, name + ': reused source files');
    checked++;
  }
  assert.ok(checked > 20, `${checked} cases analysed`);
});
