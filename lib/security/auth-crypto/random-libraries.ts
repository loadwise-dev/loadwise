// Predictable id generators (`nanoid/non-secure`, shortid) whose output becomes a token or secret.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { fileMentions, libraryInfo, resolveStable } from './shared.js';
import { landingNames, classifyName } from './random.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const nonSecureNanoid = 'nanoid/non-secure';
const messages = {
  nanoid:
    '`nanoid/non-secure` draws from `Math.random()`, so its ids are predictable and must not be tokens, codes or secrets. Import `nanoid` from `nanoid` instead.',
  shortid:
    'shortid builds its ids from a timestamp and a counter with little randomness, so they are guessable and must not be tokens, codes or secrets. Use `crypto.randomBytes` or `nanoid`.',
};

function isNonSecureCustomAlphabet(expression: Expression, context: SecurityRuleContext) {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call)) return false;
  const info = libraryInfo(call, context);
  return info?.module === nonSecureNanoid && (info.method ?? info.exported) === 'customAlphabet';
}

// A variable holding a generator: `const makeCode = customAlphabet('0123456789', 6)` from
// nanoid/non-secure, `const makeId = nanoid` or `const generate = shortid.generate`.
function aliasedGenerator(callee: Expression, context: SecurityRuleContext): keyof typeof messages | undefined {
  const value = resolveStable(callee, context);
  if (isNonSecureCustomAlphabet(value, context)) return 'nanoid';
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, context.checker);
    if (binding?.module === nonSecureNanoid && binding.exported === 'nanoid') return 'nanoid';
    return binding?.module === 'shortid' && binding.exported === 'generate' ? 'shortid' : undefined;
  }
  if (!ts.isPropertyAccessExpression(value) || value.name.text !== 'generate') return;
  const binding = importedFrom(ts.skipOuterExpressions(value.expression), context.checker);
  return binding?.module === 'shortid' && (binding.exported === 'default' || binding.exported === '*')
    ? 'shortid'
    : undefined;
}

function predictableGenerator(call: CallExpression, context: SecurityRuleContext): keyof typeof messages | undefined {
  const aliased = aliasedGenerator(ts.skipOuterExpressions(call.expression), context);
  if (aliased) return aliased;
  const info = libraryInfo(call, context);
  if (info?.module === nonSecureNanoid && (info.method ?? info.exported) === 'nanoid') return 'nanoid';
  if (info?.module !== 'shortid') return;
  const name = info.method ?? info.exported;
  if (name === 'generate' || (!info.method && (name === 'default' || name === '*'))) return 'shortid';
}

// The generators are meant for ids, so only a token, code or secret name reports.
function checkPredictableIdLibrary(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, [nonSecureNanoid, 'shortid'])) return;
  const generator = predictableGenerator(call, context);
  if (!generator) return;
  if (landingNames(call, context).map(classifyName).includes('secret'))
    context.report(call, 'insecure-random-for-secret', messages[generator]);
}

export { checkPredictableIdLibrary };
