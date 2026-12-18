import { errorCausePlan, type CauseFinding } from '../../reliability/error-cause-plan.js';
import { throwStringPlan, type ThrowStringFinding } from '../../reliability/throw-string-plan.js';
import type { Finding } from '../../shared/types.js';

type PlannedFinding = CauseFinding & ThrowStringFinding;

/**
 * The fix plans a finding carries under symbol keys, which a structured clone drops. The throw-string plan keeps only
 * the source text and file name its fix builder reads, not the whole syntax tree.
 */
interface PortablePlans {
  errorCause?: PlannedFinding[typeof errorCausePlan];
  throwString?: PlannedFinding[typeof throwStringPlan];
}

type PortableSource = NonNullable<PortablePlans['throwString']>['source'];

const knownPlans = new Set<symbol>([errorCausePlan, throwStringPlan]);

/** A finding holds data under a key no worker can return; its program is scanned on the main thread instead. */
class UnportableFinding extends Error {}

/** The plans of each finding that has any, by index, so the findings themselves can be cloned to another thread. */
function detachPlans(findings: readonly PlannedFinding[]): Array<[number, PortablePlans]> {
  const detached: Array<[number, PortablePlans]> = [];
  // One object per file, which a structured clone copies once however many plans refer to it.
  const sharedSources = new Map<string, PortableSource>();
  const portableSource = ({ text, fileName }: PortableSource): PortableSource => {
    const known = sharedSources.get(fileName);
    if (known?.text === text) return known;
    const source = { text, fileName };
    sharedSources.set(fileName, source);
    return source;
  };
  findings.forEach((finding, index) => {
    const keys = Object.getOwnPropertySymbols(finding);
    if (!keys.length) return;
    if (keys.some((key) => !knownPlans.has(key)))
      throw new UnportableFinding(`A ${finding.ruleId} finding holds data a worker thread cannot return.`);
    const { [errorCausePlan]: errorCause, [throwStringPlan]: throwString } = finding;
    detached.push([
      index,
      {
        ...(errorCause && { errorCause }),
        ...(throwString && {
          throwString: {
            ...throwString,
            source: portableSource(throwString.source),
          },
        }),
      },
    ]);
  });
  return detached;
}

function attachPlans(findings: readonly Finding[], plans: ReadonlyArray<readonly [number, PortablePlans]>): void {
  for (const [index, { errorCause, throwString }] of plans) {
    const finding: PlannedFinding = findings[index];
    if (errorCause) finding[errorCausePlan] = errorCause;
    if (throwString) finding[throwStringPlan] = throwString;
  }
}

export { attachPlans, detachPlans, UnportableFinding };
export type { PortablePlans };
