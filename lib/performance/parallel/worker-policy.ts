import { loadSourceSettings } from '../../shared/config.js';
import type { LoadwiseSettings } from '../../shared/types/settings.js';
import type { PerformancePolicy } from '../types/performance-policy.js';

/** Which performance rules a scan that runs other checkers beside performance still reports. */
interface PerformanceRuleScope {
  runsPerformance: boolean;
  ignore: readonly string[];
  /** The scan folder that rule overrides match files against. */
  directory: string;
  watch?: boolean;
}

/**
 * How a worker thread rebuilds the policy's functions, which cannot cross a thread: they close over the Loadwise
 * settings, so the worker loads the same settings file and wraps it the same way.
 */
interface PolicyRecipe {
  settingsDirectory: string;
  explicitConfig?: string;
  performanceRules?: PerformanceRuleScope;
}

/** The policy as a worker receives it: its data, and the recipe for its functions. */
interface PortablePolicy {
  data: Record<string, unknown>;
  /** The function-valued keys the policy had, which are the only ones rebuilt. */
  functions: string[];
  recipe: PolicyRecipe;
}

const rebuiltFunctions = new Set(['ruleOptions', 'isRuleEnabled', 'performanceRuleEnabled']);
// Each one-shot scan names how its policy was built; a policy without a recipe keeps its programs on the main thread.
const recipes = new WeakMap<PerformancePolicy, PolicyRecipe>();

function describePolicy<Policy extends PerformancePolicy>(policy: Policy, recipe: PolicyRecipe): Policy {
  recipes.set(policy, recipe);
  return policy;
}

function policyRecipeOf(policy: PerformancePolicy | undefined): PolicyRecipe | undefined {
  return policy && recipes.get(policy);
}

function performanceRuleFilter(
  settings: Pick<LoadwiseSettings, 'isIgnored' | 'isRuleEnabled'>,
  { runsPerformance, ignore, directory, watch = false }: PerformanceRuleScope,
): (ruleId: string, filename: string) => boolean {
  return (ruleId, filename) =>
    runsPerformance &&
    !ignore.includes(ruleId) &&
    // One-shot scans already omit ignored roots before running any source analyzer.
    (!watch || !settings.isIgnored?.(directory, filename)) &&
    settings.isRuleEnabled(ruleId, directory, filename);
}

/**
 * The policy split for a worker, or undefined when it holds a function the recipe cannot rebuild, so the scan stays
 * on the main thread.
 */
function portablePolicy(policy: PerformancePolicy | undefined, recipe: PolicyRecipe): PortablePolicy | undefined {
  const data: Record<string, unknown> = {};
  const functions: string[] = [];
  for (const [key, value] of Object.entries(policy ?? {})) {
    if (typeof value !== 'function') data[key] = value;
    else if (!rebuiltFunctions.has(key) || (key === 'performanceRuleEnabled' && !recipe.performanceRules)) return;
    else functions.push(key);
  }
  try {
    structuredClone(data);
  } catch {
    return undefined;
  }
  return { data, functions, recipe };
}

function rebuildPolicy({ data, functions, recipe }: PortablePolicy): PerformancePolicy {
  const settings = loadSourceSettings(
    { ignore: [], 'loadwise-config': recipe.explicitConfig },
    recipe.settingsDirectory,
  );
  const rebuilt: Record<string, unknown> = {
    ruleOptions: settings.ruleOptions,
    isRuleEnabled: settings.isRuleEnabled,
    performanceRuleEnabled: recipe.performanceRules && performanceRuleFilter(settings, recipe.performanceRules),
  };
  const policy: PerformancePolicy = { ...data };
  for (const key of functions) policy[key] = rebuilt[key];
  return policy;
}

export { describePolicy, performanceRuleFilter, policyRecipeOf, portablePolicy, rebuildPolicy };
export type { PerformanceRuleScope, PolicyRecipe, PortablePolicy };
