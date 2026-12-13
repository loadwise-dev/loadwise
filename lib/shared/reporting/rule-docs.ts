import { pillarOfRule } from '../rule-registry.js';

const repositoryUrl = 'https://github.com/loadwise-dev/loadwise';
const rulePagesUrl = 'https://loadwise.mintlify.app/rules';

// syntax-error skips the unparsable file instead of becoming a finding, so it has no page.
const undocumentedRules: ReadonlySet<string> = new Set(['syntax-error']);

/** The documentation page of a registered rule, or undefined for an id with no page. */
function ruleDocUrl(ruleId: string): string | undefined {
  const checker = pillarOfRule(ruleId);
  if (!checker || undocumentedRules.has(ruleId)) return undefined;
  return `${rulePagesUrl}/${checker}/${ruleId}`;
}

export { repositoryUrl, ruleDocUrl, undocumentedRules };
