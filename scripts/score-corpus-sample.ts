// Select review candidates, never verdicts. Round-robin across repositories before drawing another site in one.
import { coversRule, normalizeFile, ruleKey } from './score-corpus-metrics.js';
import type { Label, LabelResult, ScanUnit } from './score-corpus-metrics.js';
import { digest } from './score-corpus-evidence.js';

const priority: Record<string, string> = {
  perf: 'json-stringify-in-loop',
  rel: 'swallowed-error',
  maint: 'explicit-any',
  sec: 'github-actions-unpinned-action',
  a11y: 'a11y-clickable-non-interactive',
};

interface Site {
  repo: string;
  pillar: string;
  ruleId: string;
  file: string;
  line: number;
  verdict: null;
  useful: null;
}

export function sampleWarnings(
  units: readonly ScanUnit[],
  labels: Record<string, Label[]>,
  size: number,
  selectedRules?: ReadonlySet<string>,
  labelResults: readonly LabelResult[] = [],
) {
  const pools = new Map<string, Map<string, Site[]>>();
  const siteKey = (repo: string, pillar: string, ruleId: string, file: string, line: number) =>
    JSON.stringify([repo, pillar, ruleId, file, line]);
  // A label that followed its line by hash has already reviewed the finding it claimed.
  const claimedByHash = labelResults.flatMap(({ repo, label, findingLine }) =>
    findingLine === undefined ? [] : [siteKey(repo, label.pillar, label.ruleId, label.file, findingLine)],
  );
  const reviewed = new Set([
    ...Object.entries(labels).flatMap(([repo, entries]) =>
      entries.map(({ pillar, ruleId, file, line }) => siteKey(repo, pillar, ruleId, file, line)),
    ),
    ...claimedByHash,
  ]);
  for (const unit of units) {
    const { repo, pillar } = unit;
    const byRepo = pools.get(pillar) ?? new Map<string, Site[]>();
    pools.set(pillar, byRepo);
    const candidates = byRepo.get(repo) ?? [];
    byRepo.set(repo, candidates);
    for (const finding of unit.findings) {
      const { ruleId, line } = finding;
      if (
        finding.contextualReason ||
        (selectedRules && !selectedRules.has(ruleKey(pillar, ruleId))) ||
        !coversRule(pillar, ruleId, Boolean(unit.unparsedFiles), unit.standaloneOnly)
      )
        continue;
      const file = unit.resolveFile ? unit.resolveFile(finding.file) : normalizeFile(finding.file, repo);
      if (!file || unit.unparsedFiles?.has(file) || reviewed.has(siteKey(repo, pillar, ruleId, file, line))) continue;
      candidates.push({ repo, pillar, ruleId, file, line, verdict: null, useful: null });
    }
  }
  const samples: Record<string, Site[]> = {};
  for (const [pillar, byRepo] of pools) {
    const picked: Site[] = [];
    samples[pillar] = picked;
    const queues = [...byRepo.values()].map((sites) =>
      sites
        .map((site) => ({
          site,
          rank: digest(JSON.stringify(site)),
        }))
        .sort((left, right) => (left.rank < right.rank ? 1 : left.rank > right.rank ? -1 : 0)),
    );
    const next = (queue: (typeof queues)[number], preferred?: string) => {
      while (queue.length) {
        const index = preferred ? queue.findLastIndex(({ site }) => site.ruleId === preferred) : queue.length - 1;
        if (index < 0) return false;
        const [{ site }] = queue.splice(index, 1);
        const key = siteKey(site.repo, site.pillar, site.ruleId, site.file, site.line);
        if (reviewed.has(key)) continue;
        reviewed.add(key);
        picked.push(site);
        return true;
      }
      return false;
    };
    const first = queues.find((queue) => next(queue, priority[pillar]));
    if (first) queues.push(...queues.splice(queues.indexOf(first), 1));
    while (picked.length < size) {
      const before = picked.length;
      for (const queue of queues) {
        if (picked.length === size) break;
        next(queue);
      }
      if (picked.length === before) break;
    }
  }
  return samples;
}
