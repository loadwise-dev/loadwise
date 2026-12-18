import type { PillarName } from '../../shared/types/pillar-name.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';

/** The analyzer a worker thread runs for each pillar; the main thread sends pillar names, since functions cannot cross. */
async function analyzersFor(pillars: readonly PillarName[]): Promise<SourceAnalyzer[]> {
  const projects = await import('../projects.js');
  const byPillar = new Map<PillarName, SourceAnalyzer>([
    ['performance', projects.performanceAnalyzers[0]],
    ['reliability', projects.reliabilityAnalyzer],
    ['accessibility', projects.accessibilityAnalyzer],
  ]);
  if (pillars.includes('security')) {
    const { analyzeFile } = await import('../../security/analyze.js');
    byPillar.set('security', { pillar: 'security', analyzeFile });
  }
  return pillars.map((pillar) => {
    const analyzer = byPillar.get(pillar);
    if (!analyzer) throw new Error(`No ${pillar} analyzer runs on a worker thread.`);
    return analyzer;
  });
}

export { analyzersFor };
