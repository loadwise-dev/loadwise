// Which storage keys name a credential, for frontend-storage-secret-token and for postMessage payloads.
import { ts } from '../../performance/engine/compiler.js';
import { unwrapAwaited as unwrap } from './literals.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const SENSITIVE_KEY_WORDS =
  /(?:^|[^a-z0-9])(?:token|jwt|secret|password|passwd|api_?key|credentials?|bearer|private_?key)(?:$|[^a-z0-9])/;
const NON_SECRET_KEY_WORDS = /csrf|xsrf|cursor|page|theme|design|consent|device|analytics/;

function literalKeyText(node: Expression, checker: CheckerAdapter): string | undefined {
  const value = unwrap(node);
  if (ts.isTemplateExpression(value))
    return [value.head.text, ...value.templateSpans.map((span) => span.literal.text)].join('_');
  const type = checker.getTypeAtLocation(value);
  return type.flags & ts.TypeFlags.StringLiteral && typeof type.value === 'string' ? type.value : undefined;
}

// `authToken` -> `auth_token`, so the words of a camelCase key can be matched.
function isSensitiveKey(key: string) {
  const normalized = key.replaceAll(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase();
  return SENSITIVE_KEY_WORDS.test(normalized) && !NON_SECRET_KEY_WORDS.test(normalized);
}

// Only a `const` keeps its narrowed type across calls, so a mutable read or an awaited value is never trusted.
function isConstEmptyString(node: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(node)) return false;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const type = checker.getTypeAtLocation(node);
  return Boolean(type.flags & ts.TypeFlags.StringLiteral) && type.value === '';
}

// `setItem('authToken', value)` -> 'authToken'; undefined when the key is not a credential or the
// stored value is an empty string, which clears it.
function storedCredentialKey(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const key = call.arguments[0] && literalKeyText(call.arguments[0], checker);
  if (!key || !isSensitiveKey(key)) return;
  const stored = call.arguments[1] && unwrap(call.arguments[1]);
  if (stored && ts.isStringLiteralLike(stored) && stored.text === '') return;
  if (stored && isConstEmptyString(stored, checker)) return;
  return key;
}

export { isSensitiveKey, storedCredentialKey };
