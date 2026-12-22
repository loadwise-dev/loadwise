// Runs the analyzers over every source file of one TypeScript program.
import { createRequire } from 'node:module';
import path from 'node:path';
import type * as performanceRules from './analyze.js';
import type * as reliabilityRules from '../reliability/analyze.js';
import type * as accessibilityRules from '../accessibility/analyze.js';
import { withSourceScanInventories } from './scan-inventories.js';
import { sourcePillarOf } from '../shared/rule-registry.js';
import { compareFindings } from './analysis/source-inputs.js';
import { isSourceInput } from '../shared/system/source-input.js';
import { canonicalFileName } from './probe-caches.js';
import {
  diagnosticText,
  missingTypeLibraryCode,
  reportMissingTypeLibraries,
  withDiagnosticLocation,
} from './project-host.js';
import { relativeToWorkingDirectory } from '../shared/system/posix-path.js';
import { isRecord } from '../shared/system/is-record.js';
import { recordSkippedFile } from '../shared/reporting/coverage-notes.js';
import { recordUnparsedFile, unparsedFileNote } from '../shared/reporting/flow-skips.js';
import * as components from '../shared/analysis/component-scripts.js';
import { addComponentScriptFindings } from './analysis/component-script-findings.js';
import {
  locateDiagnostic,
  remainingSyntaxFailures,
  syntaxFailureMessage,
} from '../shared/analysis/valid-javascript.js';
import { collectUnresolvedPackages } from './analysis/missing-packages.js';
import type { Diagnostic, Program, SourceFile } from 'typescript';
import type { Finding, ScanResult, SkippedFile } from '../shared/types.js';
import type { PerformancePolicy } from './types/performance-policy.js';
import type { AnalyzerSkips, ProgramScanOptions } from './types/program-scan.js';
import type { SourceAnalyzer } from './types/source-analyzer.js';

const require = createRequire(import.meta.url);
const loadBuiltIn = new Map<SourceAnalyzer, () => SourceAnalyzer['analyzeFile']>();

// Go plans and worker recipes need the same analyzer identities and pillar names, but no JS rules.
// A plain method also lets callers inspect or copy the analyzer without triggering a module load.
function deferredAnalyzer(
  pillar: SourceAnalyzer['pillar'],
  load: () => Pick<SourceAnalyzer, 'analyzeFile'>,
): SourceAnalyzer {
  let implementation: SourceAnalyzer['analyzeFile'] | undefined;
  const resolve = () => (implementation ??= load().analyzeFile);
  const analyzer: SourceAnalyzer = {
    pillar,
    analyzeFile(program, source, policy) {
      return resolve()(program, source, policy);
    },
  };
  loadBuiltIn.set(analyzer, resolve);
  return analyzer;
}

// Each analyzer is { pillar, analyzeFile(program, sourceFile, policy) }.
// With more than one, every finding is stamped with its pillar (see sourcePillarOf) so the caller can
// split the report. A lone analyzer leaves the split to each finding's rule id.
const performanceAnalyzers: SourceAnalyzer[] = [
  deferredAnalyzer('performance', (): typeof performanceRules => require('./analyze.js')),
];
const reliabilityAnalyzer = deferredAnalyzer('reliability', (): typeof reliabilityRules =>
  require('../reliability/analyze.js'),
);
// Reliability needs the performance analyzer too, for the reliability rules it still finds.
const reliabilityAnalyzers: SourceAnalyzer[] = [...performanceAnalyzers, reliabilityAnalyzer];
// Nothing of accessibility lives in the performance analyzer, so `loadwise a11y` runs this one alone.
const accessibilityAnalyzer = deferredAnalyzer('accessibility', (): typeof accessibilityRules =>
  require('../accessibility/analyze.js'),
);

interface AnalyzerRun {
  readonly program: Program;
  readonly source: SourceFile;
  readonly file: string;
  readonly policy?: PerformancePolicy;
  readonly skippedFiles?: SkippedFile[];
  readonly analyzerSkips?: AnalyzerSkips;
  readonly analyzers: SourceAnalyzer[];
}

function runAnalyzers({
  program,
  source,
  file,
  policy,
  skippedFiles,
  analyzerSkips,
  analyzers,
}: AnalyzerRun): Finding[] {
  const findings: Finding[] = [];
  for (const analyzer of analyzers) {
    // One failing analyzer must not hide the findings of the other files or analyzers.
    let analyzerFindings: Finding[];
    try {
      analyzerFindings = analyzer.analyzeFile(program, source, policy);
    } catch (error) {
      if (!skippedFiles) throw error;
      const failure = error instanceof Error ? error.message : String(error);
      recordSkippedFile(
        analyzerSkips ? (analyzerSkips[analyzer.pillar] ??= []) : skippedFiles,
        { file, reason: failure },
        `The ${analyzer.pillar} analysis of ${file} failed (${failure}). Skipped that file for that analyzer.`,
      );
      continue;
    }
    for (const finding of analyzerFindings) {
      finding.file = relativeToWorkingDirectory(finding.file ?? source.fileName);
      if (Array.isArray(finding.related)) {
        finding.related = finding.related.map((location: unknown) =>
          isRecord(location) && typeof location.file === 'string' && path.isAbsolute(location.file)
            ? { ...location, file: relativeToWorkingDirectory(location.file) }
            : location,
        );
      }
      if (analyzers.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, analyzer.pillar);
      findings.push(finding);
    }
  }
  return findings;
}

function analyzeProgram(options: ProgramScanOptions): ScanResult {
  return withSourceScanInventories(() => scanProgram(options));
}

function scanProgram({
  program,
  inputs = program.getRootFileNames(),
  scanned = new Set<string>(),
  policy,
  unresolvedPackages = new Set<string>(),
  analyzers = performanceAnalyzers,
  skippedFiles,
  analyzerFailures,
  analyzerSkips,
}: ProgramScanOptions): ScanResult {
  // Resolve before per-file error handling so a missing rule module still fails the whole scan.
  for (const analyzer of analyzers) loadBuiltIn.get(analyzer)?.();
  const optionErrors = program.getOptionsDiagnostics();
  const missingLibraries = optionErrors.filter((diagnostic) => diagnostic.code === missingTypeLibraryCode);
  const fatalErrors = optionErrors.filter((diagnostic) => diagnostic.code !== missingTypeLibraryCode);
  if (fatalErrors.length) throw new Error(fatalErrors.map(diagnosticText).join('\n'));
  if (missingLibraries.length) reportMissingTypeLibraries(missingLibraries);
  const findings: Finding[] = [];
  const localFiles = new Set<SourceFile>();
  const directory = program.getCurrentDirectory();
  for (const filename of inputs.filter(isSourceInput)) {
    const source = program.getSourceFile(filename);
    if (!source) throw new Error('Unable to load source: ' + filename);
    if (localFiles.has(source)) continue;
    const analyze = (file: string) =>
      runAnalyzers({
        program,
        source,
        file,
        policy,
        skippedFiles: skippedFiles ?? analyzerFailures,
        analyzerSkips,
        analyzers,
      });
    if (addComponentScriptFindings(findings, { program, source, skippedFiles, unresolvedPackages }, analyze)) continue;
    const syntaxErrors = remainingSyntaxFailures(
      source.fileName,
      program.getSyntacticDiagnostics(source),
      locateDiagnostic,
      source.text,
    );
    const file = relativeToWorkingDirectory(source.fileName);
    // Without a list to record skips in (watch mode), invalid input still surfaces as an error.
    if (syntaxErrors.length) {
      const describe = (error: Diagnostic) => withDiagnosticLocation(error, syntaxFailureMessage(source, error));
      if (!skippedFiles) throw new Error(syntaxErrors.map(describe).join('\n'));
      const failures = syntaxErrors.map(({ code, start }) => ({
        code,
        line: source.getLineAndCharacterOfPosition(start).line,
      }));
      recordUnparsedFile(skippedFiles, source.fileName, failures, (index) =>
        unparsedFileNote(file, describe(syntaxErrors[index])),
      );
      continue;
    }
    collectUnresolvedPackages(program, source, unresolvedPackages);
    for (const finding of analyze(file)) findings.push(components.toComponentFinding(finding, source.fileName));
    // Symlinked entry paths can resolve their relative imports differently.
    scanned.add(canonicalFileName(path.resolve(directory, source.fileName)));
    localFiles.add(source);
  }
  return { scannedFiles: scanned.size, findings: findings.sort(compareFindings) };
}

export {
  accessibilityAnalyzer,
  analyzeProgram,
  performanceAnalyzers,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
  scanProgram,
};
