/** The parts of a written `loadwise-baseline.json` the tests read. */
interface BaselineCount {
  ruleId: string;
  file: string;
  fingerprint: string;
  count: number;
}

interface BaselineDocument {
  version: number;
  pillars: Record<string, { findings?: BaselineCount[] } | undefined>;
}

export type { BaselineCount, BaselineDocument };
