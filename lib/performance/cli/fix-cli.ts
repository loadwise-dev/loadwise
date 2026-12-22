// `--fix` of the TypeScript checkers: builds their site fixes for the apply loop (lib/shared/fix/checker-fix-source.ts).
import * as apply from '../../shared/fix/checker-fix-source.js';
import { isControlledAutoplayReview } from '../../shared/rules/accessibility/autoplay-review.js';
import type { Finding } from '../../shared/types.js';
import { attachSiteFixes, loadBuilders } from '../site-fix.js';

async function applyChosenFixes(
  findings: Finding[],
  ids: readonly string[],
  options: Parameters<typeof apply.applyChosenFixes>[2] = {},
): Promise<number> {
  const chosen = findings.filter((finding) => finding.id !== undefined && ids.includes(finding.id));
  if (chosen.length) {
    await loadBuilders();
    attachSiteFixes(chosen);
  }
  return apply.applyChosenFixes(findings, ids, options);
}

async function applyFixes(findings: Finding[], options: Parameters<typeof apply.applyFixes>[1] = {}): Promise<number> {
  const { all, checker, withheld = [] } = options;
  // An unattended run never applies the edits of media with playback controls, so none are built.
  const candidates =
    all && checker === 'a11y'
      ? findings.filter((finding) => finding.fix || !isControlledAutoplayReview(finding))
      : findings;
  if ((candidates.length || withheld.length) && !(await loadBuilders())) return 2;
  attachSiteFixes(candidates);
  attachSiteFixes(withheld);
  return apply.applyFixes(findings, options);
}

export { applyFixes, applyChosenFixes };
