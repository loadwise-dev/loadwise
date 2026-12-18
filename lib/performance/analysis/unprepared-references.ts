import fs from 'node:fs';
import path from 'node:path';
import { generatedConfigHint, isGeneratedConfigPath } from '../../shared/workspaces.js';

interface ReferencePlan {
  /** References to visit; a missing one outside a generated folder stays here so it fails as a config mistake. */
  followed: string[];
  /** References into a generated folder (`.nuxt`, `.svelte-kit`, ...) whose config was never generated. */
  unprepared: string[];
}

// A Nuxt 4 root tsconfig.json only references the configs `nuxi prepare` writes into `.nuxt/`, so every fresh
// checkout references configs that do not exist yet. Those are left out rather than failing the scan.
function planReferences(referencePaths: readonly string[]): ReferencePlan {
  const plan: ReferencePlan = { followed: [], unprepared: [] };
  for (const reference of referencePaths) {
    const missing = !fs.statSync(reference, { throwIfNoEntry: false });
    (missing && isGeneratedConfigPath(reference) ? plan.unprepared : plan.followed).push(reference);
  }
  return plan;
}

// One note per config, naming each command that generates its missing references.
function unpreparedReferencesNote(config: string, unprepared: readonly string[], checksFolder: boolean): string {
  const folder = path.dirname(path.resolve(config));
  const names = unprepared.map((reference) => path.relative(folder, reference).replaceAll('\\', '/'));
  const hints = [...new Set(unprepared.map(generatedConfigHint).filter(Boolean))];
  const coverage = checksFolder
    ? `checked the sources in ${folder} with default settings`
    : 'checked the project without them';
  return [
    `Note: ${path.resolve(config)} references configs that are not generated yet (${names.join(', ')}); ${coverage}.`,
    ...hints,
  ].join(' ');
}

export { planReferences, unpreparedReferencesNote };
