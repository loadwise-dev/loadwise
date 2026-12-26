// Which rules each `security.models` group covers. The security checker applies them, and `agent verdicts` suggests
// entries from them without loading the checker.
import type { ModelGroup } from './project-models.js';
import type { SinkKind } from './types.js';

interface CoveredRule {
  group: ModelGroup;
  /** How the finding's reason names what the declaration provides. */
  role: string;
}

const coveredRules = new Map<string, CoveredRule>([
  ['auth-route-without-rate-limit', { group: 'rateLimiters', role: 'a rate limiter' }],
  ['express-cookie-auth-missing-csrf', { group: 'csrfProtections', role: 'a CSRF protection' }],
  ['server-action-missing-auth', { group: 'authChecks', role: 'an authentication check' }],
]);

// The sink kind a rule's declarations use when it differs from the kind its trace runs under.
// `undefined` marks a rule whose trace only looks for request data, so no sanitizer kind fits it.
const ruleSinkKinds = new Map<string, SinkKind | undefined>([
  ['open-redirect', 'redirect'],
  ['weak-hash', undefined],
  ['plaintext-password-storage', undefined],
  ['webhook-body-without-verification', undefined],
]);

export { coveredRules, ruleSinkKinds };
