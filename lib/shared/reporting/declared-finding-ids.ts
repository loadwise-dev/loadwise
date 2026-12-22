// Finding ids that also tell identical lines apart by the declarations around them, which takes parsing the source.
import { assignLineFindingIds, disambiguateLineFindingIds } from './finding-ids.js';
import { createDeclarationPathReader } from '../analysis/declaration-path.js';
import type { Finding } from '../types.js';

function assignFindingIds(findings: Finding[], root: string): Finding[] {
  return assignLineFindingIds(findings, root, createDeclarationPathReader);
}

function disambiguateFindingIds(
  findings: Finding[],
  bases: readonly string[],
  absoluteFileOf: (finding: Finding) => string | undefined,
): Finding[] {
  return disambiguateLineFindingIds(findings, bases, absoluteFileOf, createDeclarationPathReader);
}

export { assignFindingIds, disambiguateFindingIds };
