import { CVSS } from '@turingpointde/cvss.js';

// The installed scorer handles v3 and v4. FIRST's v2 base equation and weights
// are defined in section 3.2.1 of https://www.first.org/cvss/v2/guide.
const accessVector = { L: 0.395, A: 0.646, N: 1 };
const accessComplexity = { H: 0.35, M: 0.61, L: 0.71 };
const authentication = { M: 0.45, S: 0.56, N: 0.704 };
const impactWeight = { N: 0, P: 0.275, C: 0.66 };
const optionalMetric =
  /^(?:E:(?:ND|U|POC|F|H)|RL:(?:ND|OF|TF|W|U)|RC:(?:ND|UC|UR|C)|CDP:(?:ND|N|L|LM|MH|H)|TD:(?:ND|N|L|M|H)|[CIA]R:(?:ND|L|M|H))$/;

function v2BaseScore(vector: string): number | undefined {
  const metrics = new Map<string, string>();
  const body = vector.startsWith('(') && vector.endsWith(')') ? vector.slice(1, -1) : vector;
  for (const metric of body.replace(/^CVSS:2\.0\//, '').split('/')) {
    if (!/^(?:AV|AC|Au|C|I|A):[A-Z]$/.test(metric) && !optionalMetric.test(metric)) return;
    const [key, value] = metric.split(':');
    if (metrics.has(key)) return;
    metrics.set(key, value);
  }
  const weight = (name: string, weights: Record<string, number>) => weights[metrics.get(name) ?? ''];
  const exploitability =
    20 * weight('AV', accessVector) * weight('AC', accessComplexity) * weight('Au', authentication);
  const impact =
    10.41 * (1 - (1 - weight('C', impactWeight)) * (1 - weight('I', impactWeight)) * (1 - weight('A', impactWeight)));
  if (!Number.isFinite(impact) || !Number.isFinite(exploitability)) return;
  if (metrics.get('C') === 'N' && metrics.get('I') === 'N' && metrics.get('A') === 'N') return 0;
  const score = (0.6 * impact + 0.4 * exploitability - 1.5) * 1.176;
  return Math.round(score * 10) / 10;
}

// OSV's declared severity type and the vector must describe the same CVSS version.
export function cvssScore(type: string, vector: string): number | undefined {
  if (type === 'CVSS_V2') return v2BaseScore(vector);
  const v3 = type === 'CVSS_V3' && /^CVSS:3\.[01]\//.test(vector);
  const v4 = type === 'CVSS_V4' && vector.startsWith('CVSS:4.0/');
  if (!v3 && !v4) return undefined;
  try {
    return CVSS(vector).getScore();
  } catch {
    return undefined;
  }
}
