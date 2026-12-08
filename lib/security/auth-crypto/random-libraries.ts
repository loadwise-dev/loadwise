// Predictable id generators (`nanoid/non-secure`, shortid) whose output becomes a token or secret.
import { ts } from '../../performance/engine/compiler.js';
import { fileMentions, libraryInfo } from './shared.js';
import { landingNames, classifyName } from './random.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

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

// `const makeCode = customAlphabet('0123456789', 6)` from nanoid/non-secure.
function isNonSecureGenerator(callee: Expression, context: SecurityRuleContext, checker: CheckerAdapter) {
  if (!ts.isIdentifier(callee)) return isNonSecureCustomAlphabet(callee, context);
  const declaration = checker.getSymbolAtLocation(callee)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    !!(declaration.parent.flags & ts.NodeFlags.Const) &&
    !!declaration.initializer &&
    isNonSecureCustomAlphabet(declaration.initializer, context)
  );
}

function predictableGenerator(call: CallExpression, context: SecurityRuleContext): keyof typeof messages | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (isNonSecureGenerator(callee, context, context.checker)) return 'nanoid';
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
