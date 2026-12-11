import { fileKey } from '../../shared/system/file-key.js';
import type { Finding } from '../../shared/types.js';

export const staticEmailContext =
  'The observed email template registry passes this component to renderToStaticMarkup. Static HTML has no mounted subtree to remount. Check for interactive consumers outside this scan.';

export function emailSource(file: string) {
  return /Email\.[jt]sx$/i.test(file) && !/[/\\]node_modules[/\\]/i.test(file);
}

export function emailPrograms() {
  const routes = new Map<string, string | undefined>();
  return {
    record(file: string, route: string | undefined) {
      const key = fileKey(file);
      routes.set(key, routes.has(key) && routes.get(key) !== route ? undefined : route);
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
