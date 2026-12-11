import { fileKey } from '../../shared/system/file-key.js';
import type { Finding, ProgramAdapter } from '../../shared/types.js';
import { recordEmailUses, staticEmailContext } from '../frontend/static-email-render.js';

export function emailPrograms() {
  const routes = new Map<string, string | undefined>();
  return {
    record(program: ProgramAdapter) {
      recordEmailUses(program, (file, route) => {
        const key = fileKey(file);
        routes.set(key, routes.has(key) && routes.get(key) !== route ? undefined : route);
      });
    },
    clear(findings: Iterable<Finding>) {
      for (const finding of findings) {
        if (finding.contextualReason !== staticEmailContext) continue;
        const key = finding.file && fileKey(finding.file);
        if (!key || !routes.get(key)) delete finding.contextualReason;
      }
    },
  };
}
