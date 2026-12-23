import path from 'node:path';
import { packageManifest } from '../package-root.js';
const { version: toolVersion } = packageManifest;

import {
  findingFileFor,
  findingLevel,
  positivePosition,
  repositoryFilePath,
  repositoryPathFor,
} from './finding-location.js';
import type { FindingFileLookup } from './finding-location.js';
import { conflictingFixes, createFixVerification, proposeFixes } from './sarif-fixes.js';
import type { BatchedConfig, Finding, ImpactLevel } from '../types.js';
import { incompleteReason, skippedFileNotes, type SkippedFileNote } from './report-rows.js';
import type { FormatPillar, ReportCoverage, ReportEntry, RepositoryPath } from '../types/report-formats.js';
import type { VerifiedChange, VerifiedFix } from './sarif-fixes.js';
import { rulesByPillar } from '../rule-registry.js';
import { repositoryUrl, ruleDocUrl } from '../reporting/rule-docs.js';
import { isRecord } from '../system/is-record.js';
import { securityCwe } from './security-cwe.js';
import { wcagCriteriaOf } from '../rules/accessibility/wcag-criteria.js';

const sarifSchema = 'https://json.schemastore.org/sarif-2.1.0.json';
const fingerprintKey = 'loadwise/findingId/v1';
const sourceRootId = '%SRCROOT%';

// Messages carry per-site detail, so a rule without a registered description is summarized by its
// first sentence.
function shortDescription(pillar: FormatPillar, ruleId: string, message: string) {
  const descriptions = rulesByPillar[pillar].descriptionByRule;
  const registered = Object.hasOwn(descriptions, ruleId) ? descriptions[ruleId] : undefined;
  return registered ?? message.match(/^.*?[.!?](?=\s|$)/s)?.[0] ?? message;
}

interface SarifRule {
  id: string;
  shortDescription: { text: string };
  helpUri?: string;
  defaultConfiguration?: { level: string };
  properties?: { impact: string; tags?: string[]; 'security-severity'?: string };
}

// Scores inside GitHub's bands (critical 9.0+, high 7.0-8.9, medium 4.0-6.9, low 0.1-3.9), so code
// scanning shows a severity badge on security alerts.
const securitySeverityByImpact: Readonly<Record<ImpactLevel, string>> = {
  critical: '9.5',
  high: '8.0',
  medium: '5.0',
  low: '2.0',
};

function rulesFor(pillar: FormatPillar, findings: Finding[]): SarifRule[] {
  const rules = new Map<string, SarifRule>();
  for (const { ruleId, message } of findings) {
    if (rules.has(ruleId)) continue;
    const registry = rulesByPillar[pillar].impactByRule;
    const impact = Object.hasOwn(registry, ruleId) ? registry[ruleId] : undefined;
    const cwe = pillar === 'security' && Object.hasOwn(securityCwe, ruleId) ? securityCwe[ruleId] : undefined;
    const wcagTags = pillar === 'accessibility' ? wcagCriteriaOf(ruleId).map((criterion) => `wcag-${criterion}`) : [];
    const helpUri = ruleDocUrl(ruleId);
    rules.set(ruleId, {
      id: ruleId,
      shortDescription: { text: shortDescription(pillar, ruleId, message) },
      ...(helpUri && { helpUri }),
      ...(impact && {
        defaultConfiguration: { level: findingLevel(pillar, { ruleId, message }) },
        properties: {
          impact,
          ...(pillar === 'security' && {
            tags: ['security', ...(cwe ?? []).map((id) => `external/cwe/cwe-${id}`)],
          }),
          ...(wcagTags.length > 0 && { tags: wcagTags }),
          ...(pillar === 'security' && { 'security-severity': securitySeverityByImpact[impact] }),
        },
      }),
    });
  }
  return [...rules.values()];
}

function artifactLocation(uriPath: string) {
  return { uri: uriPath.split('/').map(encodeURIComponent).join('/'), uriBaseId: sourceRootId };
}

function knownPosition(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 1 ? value : undefined;
}

function sourceRange(startLine: number | undefined, startColumn: number | undefined, source: Record<string, unknown>) {
  if (startLine === undefined) return {};
  const endLine = knownPosition(source.endLine);
  const endColumn = knownPosition(source.endColumn);
  if (endLine !== undefined && endLine < startLine) return {};
  const orderedEndColumn =
    (endLine !== undefined && endLine > startLine) ||
    (startColumn !== undefined && endColumn !== undefined && endColumn >= startColumn);
  return {
    ...(endLine !== undefined && { endLine }),
    ...(endColumn !== undefined && orderedEndColumn && { endColumn }),
  };
}

function evidenceLocation(repositoryPath: RepositoryPath, evidence: Record<string, unknown>, message?: unknown) {
  if (typeof evidence.file !== 'string' || !evidence.file || evidence.file.includes('\0')) return;
  const file = repositoryFilePath(repositoryPath, evidence.file);
  if (file === undefined) return;
  const artifact = artifactLocation(file);
  const startLine = knownPosition(evidence.line);
  const startColumn = knownPosition(evidence.column);
  return {
    physicalLocation: {
      artifactLocation: artifact,
      ...(startLine !== undefined && {
        region: {
          startLine,
          ...(startColumn !== undefined && { startColumn }),
          ...sourceRange(startLine, startColumn, evidence),
        },
      }),
    },
    ...(typeof message === 'string' && message && { message: { text: message } }),
  };
}

function evidenceFor(repositoryPath: RepositoryPath, finding: Finding) {
  const steps = Array.isArray(finding.trace)
    ? finding.trace.flatMap((step: unknown) => (isRecord(step) ? (evidenceLocation(repositoryPath, step) ?? []) : []))
    : [];
  const related = Array.isArray(finding.related)
    ? finding.related.flatMap((site: unknown) =>
        isRecord(site) ? (evidenceLocation(repositoryPath, site, site.message) ?? []) : [],
      )
    : [];
  return {
    ...(steps.length && {
      codeFlows: [
        { threadFlows: [{ locations: steps.map((location, executionOrder) => ({ location, executionOrder })) }] },
      ],
    }),
    ...(related.length && { relatedLocations: related.map((location, index) => ({ ...location, id: index + 1 })) }),
  };
}

function replacementFix({ description, changes }: VerifiedFix) {
  const files = new Map<string, Omit<VerifiedChange, 'source'>[]>();
  for (const { source, ...replacement } of changes) {
    const replacements = files.get(source.uriPath) ?? [];
    replacements.push(replacement);
    files.set(source.uriPath, replacements);
  }
  return {
    description,
    artifactChanges: Array.from(files, ([uri, replacements]) => ({
      artifactLocation: artifactLocation(uri),
      replacements: replacements.sort(
        (left, right) =>
          right.deletedRegion.startLine - left.deletedRegion.startLine ||
          right.deletedRegion.startColumn - left.deletedRegion.startColumn,
      ),
    })),
  };
}

function resultFor(
  pillar: FormatPillar,
  repositoryPath: RepositoryPath,
  findingFile: FindingFileLookup,
  finding: Finding,
  fix: VerifiedFix | undefined,
) {
  const file = findingFile(finding.file);
  const properties = {
    ...(finding.impactLevel && { impact: finding.impactLevel }),
    ...(finding.confidence && !finding.contextualReason && { confidence: finding.confidence }),
    // The real location is unknown; the result sits on line 1 of a project file so code scanning shows it.
    ...(file?.fallback && { loadwiseLocation: 'fallback' }),
  };
  return {
    ruleId: finding.ruleId,
    level: findingLevel(pillar, finding),
    message: { text: finding.message },
    // GitHub code scanning drops a result without a location; with no fallback file there is none to give.
    locations:
      file === undefined
        ? []
        : [
            {
              physicalLocation: {
                artifactLocation: artifactLocation(file.path),
                region: file.fallback
                  ? { startLine: 1 }
                  : {
                      startLine: positivePosition(finding.line),
                      startColumn: positivePosition(finding.column),
                      ...sourceRange(knownPosition(finding.line), knownPosition(finding.column), finding),
                    },
              },
            },
          ],
    ...(finding.id && { partialFingerprints: { [fingerprintKey]: finding.id } }),
    ...(Object.keys(properties).length > 0 && { properties }),
    ...evidenceFor(repositoryPath, finding),
    ...(fix && { fixes: [replacementFix(fix)] }),
  };
}

// A skipped file is coverage the run lacks, so the run is marked unsuccessful and names each file. A batched
// config is only a caveat on cross-file findings, so it stays a successful run with a note.
function invocationsFor(
  repositoryPath: RepositoryPath,
  skippedFiles: readonly SkippedFileNote[],
  batchedConfigs: readonly BatchedConfig[] | undefined,
  coverage: ReportCoverage | undefined,
) {
  const incomplete = coverage?.status === 'incomplete';
  if (!skippedFiles.length && !batchedConfigs?.length && !incomplete) return {};
  const failures = incomplete ? [{ level: 'error', message: { text: incompleteReason(coverage) } }] : [];
  const skipNotifications = skippedFiles.map(({ file, reason }) => {
    const location = repositoryFilePath(repositoryPath, file);
    return {
      level: 'error',
      message: { text: file ? `Skipped ${location ?? file}: ${reason}` : reason },
      ...(location !== undefined && {
        locations: [{ physicalLocation: { artifactLocation: artifactLocation(location) } }],
      }),
    };
  });
  const batchNotifications = (batchedConfigs ?? []).map(({ config, batches }) => ({
    level: 'note',
    message: {
      text: `${config}: analysed in ${batches} batches to fit memory; cross-file findings between batches may be missing.`,
    },
  }));
  return {
    invocations: [
      {
        executionSuccessful: !incomplete && !skippedFiles.length,
        toolExecutionNotifications: [...skipNotifications, ...batchNotifications, ...failures],
      },
    ],
  };
}

function runFor(
  { pillar, root, repositoryDirectory, report, coverage }: ReportEntry,
  repositoryPath: RepositoryPath,
  fixes: readonly (VerifiedFix | undefined)[],
) {
  const findings = report?.findings ?? [];
  const artifacts = new Map<
    string,
    { location: ReturnType<typeof artifactLocation>; encoding: string; hashes: Record<string, string> }
  >();
  for (const fix of fixes) {
    for (const { source } of fix?.changes ?? []) {
      if (artifacts.has(source.uriPath)) continue;
      artifacts.set(source.uriPath, {
        location: artifactLocation(source.uriPath),
        encoding: 'UTF-8',
        hashes: { 'sha-256': source.sha256 },
      });
    }
  }
  // Findings can be relative to the caller's cwd even when this scan only covers a package.
  const scanRoot = path.resolve(repositoryDirectory ?? root);
  const scope = repositoryPath(scanRoot);
  const findingFile = findingFileFor(repositoryPath, scanRoot);
  const category = scope
    ? `loadwise/${pillar}/${scope.split('/').map(encodeURIComponent).join('/')}/`
    : `loadwise/${pillar}/`;
  return {
    columnKind: 'utf16CodeUnits',
    tool: {
      driver: {
        name: 'loadwise',
        version: toolVersion,
        informationUri: repositoryUrl,
        rules: rulesFor(pillar, findings),
      },
    },
    automationDetails: { id: category },
    originalUriBaseIds: { [sourceRootId]: { description: { text: 'Root of the checked repository or project.' } } },
    ...(artifacts.size && { artifacts: [...artifacts.values()] }),
    results: findings.map((finding, index) => resultFor(pillar, repositoryPath, findingFile, finding, fixes[index])),
    ...invocationsFor(repositoryPath, skippedFileNotes(report?.skippedFiles), report?.batchedConfigs, coverage),
  };
}

function formatSarif(entries: readonly ReportEntry[]): string {
  const verification = createFixVerification();
  const prepared = entries
    .filter((entry) => entry.report || entry.coverage?.status === 'incomplete')
    .map((entry) => {
      const repositoryPath = repositoryPathFor(entry.root, entry.repositoryDirectory, entry.workspace);
      return {
        entry,
        repositoryPath,
        proposals: entry.report ? proposeFixes({ ...entry, report: entry.report }, repositoryPath, verification) : [],
      };
    });
  // With incomplete source coverage, we cannot rule out a conflict with an unchecked proposal.
  const conflicts = verification.incomplete
    ? undefined
    : conflictingFixes(prepared.flatMap(({ proposals }) => proposals));
  const runs = prepared.map(({ entry, repositoryPath, proposals }) =>
    runFor(
      entry,
      repositoryPath,
      proposals.map(({ fix }) => (fix && conflicts && !conflicts.has(fix) ? fix : undefined)),
    ),
  );
  return JSON.stringify({ version: '2.1.0', $schema: sarifSchema, runs }, null, 2);
}

export { formatSarif };
