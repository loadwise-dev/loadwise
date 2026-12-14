import semver from 'semver';
import type { AffectedPackage, OsvRange, OsvVulnerability } from '../types/osv-vulnerability.js';

interface Boundary {
  kind: 'introduced' | 'fixed' | 'last_affected';
  version: string;
}

interface Timeline {
  boundaries: Boundary[];
  limits: string[];
}

function readTimeline(range: OsvRange): Timeline | undefined {
  if (!range || !['SEMVER', 'ECOSYSTEM'].includes(range.type) || !Array.isArray(range.events)) return;
  const boundaries: Boundary[] = [];
  const limits: string[] = [];
  for (const event of range.events) {
    if (!event || Object.keys(event).length !== 1) return;
    if (event.limit !== undefined) {
      if (event.limit !== '*' && !semver.valid(event.limit)) return;
      limits.push(event.limit);
      continue;
    }
    const kind = (['introduced', 'fixed', 'last_affected'] as const).find((key) => event[key] !== undefined);
    if (!kind) return;
    const version = event[kind];
    if (typeof version !== 'string' || (!(kind === 'introduced' && version === '0') && !semver.valid(version))) return;
    boundaries.push({ kind, version });
  }
  if (!boundaries.some(({ kind }) => kind === 'introduced')) return;
  if (boundaries.some(({ kind }) => kind === 'fixed') && boundaries.some(({ kind }) => kind === 'last_affected'))
    return;
  boundaries.sort((left, right) => {
    if (left.version === '0' || right.version === '0')
      return Number(right.version === '0') - Number(left.version === '0');
    // A reintroduction at the same boundary keeps that release affected.
    return (
      semver.compare(left.version, right.version) ||
      Number(left.kind === 'introduced') - Number(right.kind === 'introduced')
    );
  });
  return { boundaries, limits };
}

// OSV's limit events bound the entire timeline; last_affected includes its endpoint, fixed excludes it.
function affectsVersion({ boundaries, limits }: Timeline, candidate: string): boolean {
  if (limits.length && !limits.some((limit) => limit === '*' || semver.lt(candidate, limit))) return false;
  let affected = false;
  for (const { kind, version } of boundaries) {
    const order = version === '0' ? 1 : semver.compare(candidate, version);
    if (order < 0) break;
    if (kind !== 'last_affected' || order > 0) affected = kind === 'introduced';
  }
  return affected;
}

function upgradeBoundaries(timeline: Timeline, installed: string): string[] {
  return timeline.boundaries
    .filter(({ kind, version }) => kind === 'fixed' && semver.gt(version, installed))
    .map(({ version }) => version.trim());
}

function fixedVersion(
  vulnerabilities: OsvVulnerability[],
  name: string,
  installed: string,
  ecosystem: 'npm' | 'crates.io' = 'npm',
): string | undefined {
  if (!semver.valid(installed)) return;
  const candidates = new Set<string>();
  const timelines: Timeline[] = [];
  const affectedVersions = new Set<string>();
  const affectedPackages: AffectedPackage[] = [];
  for (const advisory of vulnerabilities) {
    if (!Array.isArray(advisory.affected)) return;
    const entries = advisory.affected.filter(
      (entry) => entry?.name === name && (entry.ecosystem ?? 'npm') === ecosystem,
    );
    if (!entries.length) return;
    affectedPackages.push(...entries);
  }
  for (const { ranges, versions } of affectedPackages) {
    // Older cached records did not retain explicit affected versions. Keep reporting the advisory until refresh.
    if (!Array.isArray(versions) || !Array.isArray(ranges)) return;
    if (!ranges.length && !versions.length) return;
    for (const version of versions) {
      const normalized = semver.valid(version);
      if (!normalized) return;
      affectedVersions.add(normalized);
    }
    // A commit timeline cannot be compared to release numbers. A GIT-only advisory must
    // still block upgrades inferred from other advisories.
    const hasReleaseRange = ranges.some((range) => range?.type === 'SEMVER' || range?.type === 'ECOSYSTEM');
    for (const range of ranges) {
      if (range?.type === 'GIT' && hasReleaseRange) continue;
      const timeline = readTimeline(range);
      if (!timeline) return;
      timelines.push(timeline);
      for (const candidate of upgradeBoundaries(timeline, installed)) candidates.add(candidate);
    }
  }
  return [...candidates]
    .sort(semver.compare)
    .find(
      (candidate) =>
        !affectedVersions.has(new semver.SemVer(candidate).version) &&
        !timelines.some((timeline) => affectsVersion(timeline, candidate)),
    );
}

export { fixedVersion };
