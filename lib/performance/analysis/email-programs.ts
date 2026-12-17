import { fileKey } from '../../shared/system/file-key.js';
import type { Finding, ProgramAdapter } from '../../shared/types.js';
import { recordEmailUses, staticEmailContext } from '../frontend/static-email-render.js';

export function emailPrograms() {
  const routes = new Map<string, string | undefined>();
  function addRoute(file: string, route: string | undefined) {
    const key = fileKey(file);
    routes.set(key, routes.has(key) && routes.get(key) !== route ? undefined : route);
  }
  return {
    record(program: ProgramAdapter) {
      recordEmailUses(program, addRoute);
    },
    /** Adds the uses a worker thread recorded for one program, in the order it found them. */
    addRoutes(uses: Iterable<readonly [string, string | undefined]>) {
      for (const [file, route] of uses) addRoute(file, route);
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
