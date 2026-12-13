import type { Pillar } from '../types.js';
import type { PillarName } from '../types/pillar-name.js';

// Keep this table independent of scanner and rule imports. It is shared by the Node launcher,
// CLI selection, config validation and source report splitting. Insertion order is report order.
export const reportNames = {
  perf: 'performance',
  rel: 'reliability',
  maint: 'maintainability',
  sec: 'security',
  a11y: 'accessibility',
} as const satisfies Record<Pillar, PillarName>;

// The checker never started because the folder has no tsconfig.json or jsconfig.json.
export const noSourceConfigReason = 'no-source-config';

export const pillarNames: readonly string[] = Object.keys(reportNames);
export const pillarOrder: readonly PillarName[] = Object.values(reportNames);

export function checkerDetails(name: Pillar) {
  const jsonKey = reportNames[name];
  return { name, jsonKey, title: jsonKey[0].toUpperCase() + jsonKey.slice(1) };
}

function isPillar(name: string): name is Pillar {
  return Object.hasOwn(reportNames, name);
}

// "performance and security", or "performance, reliability and security".
export function titleList(names: readonly string[]): string {
  const titles = names.map((name) => (isPillar(name) ? reportNames[name] : name));
  return titles.length < 2 ? titles.join('') : `${titles.slice(0, -1).join(', ')} and ${titles[titles.length - 1]}`;
}
