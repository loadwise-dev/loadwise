import { ts } from '../../shared/analysis/compiler.js';
import { modulePathOf } from '../analysis/call-syntax.js';
import { staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { checkSdkCall, lacksOutputCap } from './llm-sdk-calls.js';
import type { CallExpression, ElementAccessExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'llm-call-without-max-tokens';
// The OpenAI resources whose create(), parse() and stream() have an optional output cap. Anthropic's messages.create is
// absent on purpose: its types require max_tokens, so the call cannot omit it.
const RESOURCE_TYPES = ['Completions', 'Responses'];
const OUTPUT_CAP_KEYS = ['max_tokens', 'max_completion_tokens', 'max_output_tokens'];

// `a.b`, `a['b']` or `(a).b` when the member read is one of `names`.
function memberAccess(
  expression: Expression,
  names: readonly string[],
): PropertyAccessExpression | ElementAccessExpression | undefined {
  const access = unwrapExpression(expression);
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  const name = staticMemberName(access);
  return name !== undefined && names.includes(name) ? access : undefined;
}

function outputCapTarget(call: CallExpression) {
  // parse() and stream() take the same options as create(), on chat.completions, beta.chat.completions and responses.
  const callee = memberAccess(call.expression, ['create', 'parse', 'stream']);
  const resource = callee && memberAccess(callee.expression, ['completions', 'responses']);
  if (!resource) return;
  // The legacy `client.completions` resource takes only `max_tokens`, so the chat remedy would not apply.
  const chat = staticMemberName(resource) === 'completions';
  if (chat && !memberAccess(resource.expression, ['chat'])) return;
  return { resource, key: chat ? 'max_completion_tokens' : 'max_output_tokens' };
}

function acceptsOutputCap(call: CallExpression, checker: CheckerAdapter, key: string): boolean {
  // Check the installed SDK signature. Some chat versions support only the legacy max_tokens key.
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration) || !modulePathOf(declaration)?.startsWith('openai/'))
    return false;
  const parameter = declaration.parameters[0];
  return parameter !== undefined && checker.getTypeAtLocation(parameter).getProperty(key) !== undefined;
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const [firstArgument] = call.arguments;
  const options = unwrapExpression(firstArgument);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const target = outputCapTarget(call);
  if (!target) return checkSdkCall(call, options, context);
  if (!lacksOutputCap(options, context.checker, OUTPUT_CAP_KEYS)) return;
  if (!context.isPackageType(target.resource, ['openai'], RESOURCE_TYPES)) return;
  const { key: outputCapKey } = target;
  const budget = context.ruleOption?.(RULE_ID, 'maxOutputTokens');
  const canReview =
    typeof budget === 'number' &&
    Number.isSafeInteger(budget) &&
    budget > 0 &&
    acceptsOutputCap(call, context.checker, outputCapKey);
  context.report(
    call,
    RULE_ID,
    'This OpenAI call sets no output token limit, so a long or runaway completion is billed in full and holds the request open. Set `max_completion_tokens` (chat completions) or `max_output_tokens` (responses) to a limit the feature can justify.',
    undefined,
    canReview
      ? { configuredOutputBudget: budget, outputCapKey, fixSelectionKey: `${outputCapKey}=${budget}` }
      : undefined,
  );
}

export { check, outputCapTarget };
