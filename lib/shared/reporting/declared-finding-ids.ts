// Finding ids that also tell identical lines apart by the declarations around them, which takes parsing the source.
import { assignLineFindingIds, disambiguateLineFindingIds } from './finding-ids.js';
import type { DeclarationPaths } from './finding-ids.js';
import { readAnchors } from './anchors.js';
import type { Finding } from '../types.js';

const engineDeclarationPaths: DeclarationPaths = (requestedLines) => {
  const locations = [...requestedLines].flatMap(([file, lines]) => [...lines].map((line) => ({ file, line })));
  const anchors = readAnchors(locations);
  const locationKey = (file: string, line: number) => file + '\0' + line;
  const paths = new Map(
    locations.map(({ file, line }, index) => [locationKey(file, line), anchors[index]?.declarationPath]),
  );
  return (file, line) => (line === undefined ? undefined : paths.get(locationKey(file, line))) ?? [];
};

function assignFindingIds(findings: Finding[], root: string): Finding[] {
  return assignLineFindingIds(findings, root, engineDeclarationPaths);
}

function disambiguateFindingIds(
  findings: Finding[],
  bases: readonly string[],
  absoluteFileOf: (finding: Finding) => string | undefined,
): Finding[] {
  return disambiguateLineFindingIds(findings, bases, absoluteFileOf, engineDeclarationPaths);
}

export { assignFindingIds, disambiguateFindingIds };
