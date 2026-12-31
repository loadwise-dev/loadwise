import { readRuleData } from '../rule-data.js';
import { pillarOfRule } from '../rule-registry.js';

const repositoryUrl = 'https://github.com/loadwise-dev/loadwise';
const policy = readRuleData<{ rulePagesUrl: string; undocumentedRules: string[] }>('policy.json');
const { rulePagesUrl } = policy;

// syntax-error skips the unparsable file instead of becoming a finding, so it has no page.
const undocumentedRules: ReadonlySet<string> = new Set(policy.undocumentedRules);

/** The documentation page of a registered rule, or undefined for an id with no page. */
function ruleDocUrl(ruleId: string): string | undefined {
  const checker = pillarOfRule(ruleId);
  if (!checker || undocumentedRules.has(ruleId)) return undefined;
  return `${rulePagesUrl}/${checker}/${ruleId}`;
}

export { repositoryUrl, ruleDocUrl, undocumentedRules };
