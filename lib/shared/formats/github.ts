import {
  findingFileFor,
  findingLevel,
  positivePosition,
  repositoryFilePath,
  repositoryPathFor,
} from './finding-location.js';
import type { FindingFileLookup } from './finding-location.js';
import { incompleteReason, skippedFileNotes, type SkippedFileNote } from './report-rows.js';
import { impactRankOf, limitPerImpact, unrankedImpact } from './finding-impact.js';
import type { Finding } from '../types.js';
import type { FindingLevel, FormatPillar, ReportEntry, RepositoryPath } from '../types/report-formats.js';

// GitHub workflow commands: the message escapes % and line breaks, and properties also escape : and
// ,.
const commandNames: Record<FindingLevel, string> = { error: 'error', warning: 'warning', note: 'notice' };

function escapeData(text: string) {
  return String(text).replaceAll('%', '%25').replaceAll('\r', '%0D').replaceAll('\n', '%0A');
}

function escapeProperty(text: string) {
  return escapeData(text).replaceAll(':', '%3A').replaceAll(',', '%2C');
}

// Without a file inside the repository, the annotation goes on line 1 of the project's fallback file, or is
// left unattached when there is none, rather than naming a directory.
function annotationPosition(findingFile: FindingFileLookup, finding: Finding): string[] {
  const file = findingFile(finding.file);
  if (file === undefined) return [];
  if (file.fallback) return [`file=${escapeProperty(file.path)}`, 'line=1'];
  return [
    `file=${escapeProperty(file.path)}`,
    `line=${positivePosition(finding.line)}`,
    `col=${positivePosition(finding.column)}`,
  ];
}

interface Annotation {
  level: FindingLevel;
  rank: number;
  // Location resolution may touch disk. Only pay for the annotations GitHub can show.
  command: () => string;
}

function annotation(pillar: FormatPillar, findingFile: FindingFileLookup, finding: Finding): Annotation {
  const level = findingLevel(pillar, finding);
  return {
    level,
    rank: impactRankOf(finding),
    command: () => {
      const properties = [...annotationPosition(findingFile, finding), `title=${escapeProperty(finding.ruleId)}`];
      return `::${commandNames[level]} ${properties.join(',')}::${escapeData(finding.message)}`;
    },
  };
}

function skippedFileAnnotation(repositoryPath: RepositoryPath, { file, reason }: SkippedFileNote): Annotation {
  return {
    level: 'warning',
    rank: unrankedImpact,
    command: () => {
      const location = repositoryFilePath(repositoryPath, file);
      const property = location === undefined ? '' : `file=${escapeProperty(location)},`;
      return `::warning ${property}title=skipped-file::${escapeData(reason)}`;
    },
  };
}

// GitHub shows at most 10 annotations of each level per step and silently drops the rest, so the
// highest-impact ones are kept and the remainder is counted in a closing notice. That notice is itself a
// note-level annotation, so it takes one of the note slots when notes were cut.
const maxAnnotationsPerLevel = 10;

function omittedNotice(omitted: number): string {
  const noun = omitted === 1 ? 'annotation is' : 'annotations are';
  return `::notice title=loadwise::${escapeData(
    `${omitted} more ${noun} not shown (GitHub displays at most ${maxAnnotationsPerLevel} per level). ` +
      'For the full report, repeat the scan in the CLI with the same filters and comparison base, choosing --format json instead of --format github.',
  )}`;
}

function keepHighestImpact(ranked: readonly Annotation[], noteLimit: number): Annotation[] {
  const limits: Record<FindingLevel, number> = {
    error: maxAnnotationsPerLevel,
    warning: maxAnnotationsPerLevel,
    note: noteLimit,
  };
  const shownPerLevel: Record<FindingLevel, number> = { error: 0, warning: 0, note: 0 };
  return ranked.filter(({ level }) => shownPerLevel[level]++ < limits[level]);
}

function limitAnnotations(annotations: Annotation[], total: number): string[] {
  const ranked = annotations.sort((left, right) => right.rank - left.rank);
  let kept = keepHighestImpact(ranked, maxAnnotationsPerLevel);
  if (kept.length < total && kept.filter(({ level }) => level === 'note').length === maxAnnotationsPerLevel)
    kept = keepHighestImpact(ranked, maxAnnotationsPerLevel - 1);
  const commands = kept.map(({ command }) => command());
  if (kept.length < total) commands.push(omittedNotice(total - kept.length));
  return commands;
}

// entries: [{ pillar, root, report }] with a null report for a checker that did not run.
function formatGithub(entries: readonly ReportEntry[]): string {
  const retain = {
    error: limitPerImpact(maxAnnotationsPerLevel),
    warning: limitPerImpact(maxAnnotationsPerLevel),
    note: limitPerImpact(maxAnnotationsPerLevel),
  };
  const annotations: Annotation[] = [];
  let total = 0;
  function add(item: Annotation) {
    total++;
    if (retain[item.level](item.rank)) annotations.push(item);
  }
  for (const { pillar, root, repositoryDirectory, workspace, report, coverage } of entries) {
    if (coverage?.status === 'incomplete') {
      add({
        level: 'warning',
        rank: Number.POSITIVE_INFINITY,
        command: () => `::warning title=loadwise::${escapeData(pillar + ': ' + incompleteReason(coverage, report))}`,
      });
    }
    if (!report) continue;
    const repositoryPath = repositoryPathFor(root, repositoryDirectory, workspace);
    const findingFile = findingFileFor(repositoryPath, repositoryDirectory ?? root, workspace);
    for (const finding of report.findings) add(annotation(pillar, findingFile, finding));
    for (const skipped of skippedFileNotes(report.skippedFiles)) add(skippedFileAnnotation(repositoryPath, skipped));
  }
  return limitAnnotations(annotations, total).join('\n');
}

export { formatGithub, escapeData, escapeProperty };
