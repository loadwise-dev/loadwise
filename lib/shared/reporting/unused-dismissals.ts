// `// loadwise-reviewed <rule-id> -- <reason>` comments that no longer sit above a finding of their rule, like ESLint's
// reportUnusedDisableDirectives. A comment is judged only when its rule ran in this scan, so a checker that was not
// selected, a rule that is turned off or ignored, and files the scan never reads leave their comments alone.
import fs from 'node:fs';
import path from 'node:path';
import { syntaxBatch } from '../system/syntax-engine.js';
import { testPathKindInProject } from '../test-paths.js';
import { pillarOfRule } from '../rule-registry.js';
import { listFiles } from '../system/project-files.js';
import { listNonLinkFiles } from '../system/git-inventory.js';
import { relativePosix } from '../system/posix-path.js';
import type { PillarName } from '../types/pillar-name.js';
import type { LoadwiseSettings } from '../types/settings.js';

const unusedDismissalRuleId = 'unused-dismissal';
const sourceFilePattern = /\.[cm]?[jt]sx?$/i;
const declarationFilePattern = /\.d\.[cm]?ts$/i;

/** A finding the scan reported, whether shown or hidden as contextual. `file` is absolute. */
interface ReportedSite {
  ruleId: string;
  file: string;
  line: number;
}

interface UnusedDismissalScan {
  directory: string;
  settings: LoadwiseSettings;
  selectedPillars: readonly PillarName[];
  ignoredRules: readonly string[];
  sites: readonly ReportedSite[];
}

interface UnusedDismissal {
  ruleId: typeof unusedDismissalRuleId;
  /** The rule the comment names. */
  dismissedRule: string;
  file: string;
  line: number;
  message: string;
}

// Git lists tracked and unignored files, so ignored folders such as dist stay out; a folder that is no checkout falls
// back to a plain walk.
function projectFiles(directory: string): string[] {
  const files = listNonLinkFiles(directory);
  return (files ?? listFiles(directory)).map((file) => path.resolve(directory, file));
}

function isScannedFile(file: string, { directory, settings }: UnusedDismissalScan): boolean {
  if (!sourceFilePattern.test(file) || declarationFilePattern.test(file)) return false;
  // Tests are treated differently by many rules, so a comment there cannot be judged from the scan alone.
  if (testPathKindInProject(relativePosix(directory, file)) !== undefined) return false;
  return !settings.isIgnored?.(directory, file);
}

// Per file: an override can turn the rule off for this file while it runs elsewhere.
function ruleRan(
  ruleId: string,
  file: string,
  { selectedPillars, ignoredRules, settings }: UnusedDismissalScan,
): boolean {
  const pillar = pillarOfRule(ruleId);
  return (
    pillar !== undefined &&
    selectedPillars.includes(pillar) &&
    !ignoredRules.includes(ruleId) &&
    settings.mayEnableRule(ruleId) &&
    settings.isRuleEnabled(ruleId, file)
  );
}

function unusedDismissalMessage(ruleId: string): string {
  return `This \`loadwise-reviewed ${ruleId}\` comment no longer dismisses a ${ruleId} finding on the next line. Remove it, or move it back above the flagged line.`;
}

// Only a file that holds such a comment is sent to the engine, all of them in one request.
function filesWithDirectives(scan: UnusedDismissalScan): { file: string; text: string }[] {
  return projectFiles(scan.directory).flatMap((file) => {
    if (!isScannedFile(file, scan)) return [];
    let text: string;
    try {
      text = fs.readFileSync(file, 'utf8');
    } catch {
      // A file that vanished or cannot be read has no comments to judge.
      return [];
    }
    return text.includes('-reviewed') ? [{ file, text }] : [];
  });
}

function findUnusedDismissals(scan: UnusedDismissalScan): UnusedDismissal[] {
  const sitesByFile = new Map<string, ReportedSite[]>();
  for (const site of scan.sites) sitesByFile.set(site.file, [...(sitesByFile.get(site.file) ?? []), site]);
  const unused: UnusedDismissal[] = [];
  const sources = filesWithDirectives(scan);
  syntaxBatch('reviewDirectives', sources).forEach((answer, index) => {
    if (answer instanceof Error) throw answer;
    const { file } = sources[index];
    for (const { ruleId, line } of answer.directives) {
      if (!ruleRan(ruleId, file, scan)) continue;
      // A file-level finding is reported on line 1, where the comment is line 1 itself.
      const used = (sitesByFile.get(file) ?? []).some(
        (site) => site.ruleId === ruleId && (site.line === line + 1 || (line === 1 && site.line === 1)),
      );
      if (used) continue;
      unused.push({
        ruleId: unusedDismissalRuleId,
        dismissedRule: ruleId,
        file: relativePosix(scan.directory, file),
        line,
        message: unusedDismissalMessage(ruleId),
      });
    }
  });
  return unused.sort((left, right) => left.file.localeCompare(right.file) || left.line - right.line);
}

export { findUnusedDismissals, unusedDismissalRuleId };
export type { ReportedSite, UnusedDismissal, UnusedDismissalScan };
