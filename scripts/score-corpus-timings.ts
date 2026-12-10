// Wall-time table for score-corpus.

import { PILLARS } from './scorecard.js';

const TIMING_REPO_COLUMN_WIDTH = 16;
const TIMING_COLUMN_WIDTH = 9;

/** Wall time of one repo and pillar scan, in milliseconds. */
export interface UnitTiming {
  repo: string;
  pillar: string;
  ms: number;
}

// One row per repo with the wall time of each pillar scan and their sum. Scans overlap under a
// concurrent pool, so the sum is aggregate scan time, not the repo's elapsed time.
export function formatTimings(timings: readonly UnitTiming[]): string {
  const pillars = Object.keys(PILLARS);
  const line = (name: string, cells: readonly (string | number)[]) =>
    name.padEnd(TIMING_REPO_COLUMN_WIDTH) + cells.map((cell) => String(cell).padStart(TIMING_COLUMN_WIDTH)).join('');
  if (timings.length > 0 && timings.every((entry) => entry.pillar === 'combined')) {
    const rows = [...timings].sort((a, b) => a.repo.localeCompare(b.repo)).map((entry) => line(entry.repo, [entry.ms]));
    return [line('wall ms', ['combined']), ...rows].join('\n');
  }
  const msByRepo = new Map<string, Map<string, number>>();
  for (const { repo, pillar, ms } of timings) {
    const byPillar = msByRepo.get(repo) ?? new Map<string, number>();
    byPillar.set(pillar, ms);
    msByRepo.set(repo, byPillar);
  }
  const rows = [...msByRepo.keys()]
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((repo) => {
      const byPillar = msByRepo.get(repo) ?? new Map<string, number>();
      const total = [...byPillar.values()].reduce((sum, ms) => sum + ms, 0);
      return line(repo, [...pillars.map((pillar) => byPillar.get(pillar) ?? '-'), total]);
    });
  return [line('wall ms', [...pillars, 'sum']), ...rows].join('\n');
}

/** Recorded wall times of a full run: `repo/pillar` -> ms, plus the scheduling that produced them. */
export interface TimingBaseline {
  /** `--concurrency` and `--heavy-concurrency` as given; contention changes wall times. */
  schedule: string;
  ms: Record<string, number>;
}

// A scan this much slower than its recorded time, and by at least the margin, is worth a look:
// the margin keeps small repositories from warning on noise.
const SLOWDOWN_RATIO = 1.5;
const SLOWDOWN_MARGIN_MS = 30_000;

// A partial run keeps the stored times of the units it did not scan when the schedule matches, and a
// run without timings (saved reports) keeps the stored baseline as is.
export function timingBaseline(
  timings: readonly UnitTiming[],
  schedule: string,
  previous?: TimingBaseline,
): TimingBaseline | undefined {
  if (!timings.length) return previous;
  const kept = previous?.schedule === schedule ? previous.ms : {};
  const measured = Object.fromEntries(timings.map(({ repo, pillar, ms }) => [`${repo}/${pillar}`, ms]));
  return { schedule, ms: { ...kept, ...measured } };
}

// Warnings for scans that slowed down well past the baseline, so a quadratic rule shows up the
// day it lands. Runs with a different schedule are not comparable and get one note instead.
export function findSlowdowns(
  timings: readonly UnitTiming[],
  baseline: TimingBaseline | undefined,
  schedule: string,
): string[] {
  if (!baseline || !timings.length) return [];
  if (baseline.schedule !== schedule)
    return [
      `Timing baseline was recorded with ${baseline.schedule}; this run used ${schedule}, so it is not compared.`,
    ];
  const warnings: string[] = [];
  for (const { repo, pillar, ms } of timings) {
    const before = baseline.ms[`${repo}/${pillar}`];
    if (before === undefined || ms <= before * SLOWDOWN_RATIO || ms - before < SLOWDOWN_MARGIN_MS) continue;
    warnings.push(`${repo}/${pillar} took ${Math.round(ms / 1000)} s, up from ${Math.round(before / 1000)} s.`);
  }
  return warnings;
}
