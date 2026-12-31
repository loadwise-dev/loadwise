import type { Finding } from '../types.js';

const rankLabels: Readonly<Partial<Record<string, string>>> = {
  request: 'request path',
  background: 'background job',
  script: 'script or migration',
  test: 'test',
};

// Undefined for unknown, so text output only names ranks that tell the reader something.
function hotPathLabel(finding: Finding): string | undefined {
  return finding.hotPath ? rankLabels[finding.hotPath.rank] : undefined;
}

export { hotPathLabel };
