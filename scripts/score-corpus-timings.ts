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
