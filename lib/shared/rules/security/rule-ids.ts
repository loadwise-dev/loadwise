// Plain data, so every command can validate --ignore against security ids without loading rule
// code. Each group lists its own ids in <group>/rule-ids.cjs; this file only merges them.
import injectionRules from './injection/rule-ids.js';
import requestForgeryRules from './request-forgery/rule-ids.js';
import authCryptoRules from './auth-crypto/rule-ids.js';
import exposureRules from './exposure/rule-ids.js';
import depsRules from '../../../security/deps/rule-ids.js';
import filesRules from './files/rule-ids.js';
import type { ImpactLevel } from '../../types.js';

interface RuleInfo {
  group: string;
  needs: string;
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const movedRuleInfo: Record<string, RuleInfo> = {
  'drizzle-scope-unverified': { group: 'moved', needs: 'types' },
  'pg-dynamic-query-text': { group: 'moved', needs: 'types' },
  'prisma-scope-unverified': { group: 'moved', needs: 'types' },
};

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const phase5Rules: Record<string, { needs: string }> = {
  'express-cookie-auth-missing-csrf': { needs: 'syntax' },
  'graphql-batching-unbounded': { needs: 'syntax' },
  'jwt-weak-secret-literal': { needs: 'syntax' },
  'server-action-missing-auth': { needs: 'syntax' },
  'ssrf-redirect-bypass': { needs: 'syntax' },
  'vm-sandbox-escape': { needs: 'syntax' },
};

const groups: Record<string, Record<string, { needs: string }>> = {
  scope: {
    'knex-scope-unverified': { needs: 'types' },
    'kysely-scope-unverified': { needs: 'types' },
    'mikro-orm-scope-unverified': { needs: 'types' },
    'mongodb-scope-unverified': { needs: 'types' },
    'mongoose-scope-unverified': { needs: 'types' },
    'sequelize-scope-unverified': { needs: 'types' },
    'typeorm-scope-unverified': { needs: 'types' },
  },
  injection: injectionRules,
  'request-forgery': requestForgeryRules,
  'auth-crypto': authCryptoRules,
  exposure: exposureRules,
  deps: depsRules,
  files: filesRules,
  phase5: phase5Rules,
};

const ruleInfo: Record<string, RuleInfo> = { ...movedRuleInfo };
for (const [group, rules] of Object.entries(groups)) {
  for (const [ruleId, info] of Object.entries(rules)) {
    if (Object.hasOwn(ruleInfo, ruleId)) throw new Error('Duplicate security rule id: ' + ruleId);
    ruleInfo[ruleId] = { group, ...info };
  }
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const impactByRule: Readonly<Record<string, ImpactLevel>> = {
  'angular-bypass-security-trust': 'high',
  'auth-route-without-rate-limit': 'medium',
  'azure-pipelines-script-injection': 'high',
  'bcrypt-low-cost': 'medium',
  'bitbucket-pipelines-script-injection': 'high',
  'bitbucket-pipelines-unpinned-image': 'low',
  'circleci-script-injection': 'high',
  'circleci-unpinned-image': 'low',
  'circleci-unpinned-orb': 'medium',
  'client-env-secret-exposed': 'critical',
  'code-injection': 'critical',
  'command-injection': 'critical',
  'committed-secret': 'critical',
  'compose-hardcoded-secret': 'high',
  'config-cors-credentials-any-origin': 'medium',
  'config-unsafe-security-header': 'low',
  'cookie-missing-security-flags': 'high',
  'cors-credentials-any-origin': 'high',
  'cors-origin-regex-unanchored': 'medium',
  'csharp-binaryformatter-request-deserialization': 'high',
  'csharp-ef-from-sql-raw': 'high',
  'csharp-process-start': 'medium',
  'database-error-in-response': 'medium',
  'dependency-known-vulnerability': 'medium',
  'discarded-signature-verification-result': 'high',
  'dockerfile-add-remote-url': 'medium',
  'dockerfile-npm-install': 'low',
  'dockerfile-runs-as-root': 'medium',
  'dockerfile-secret-in-build': 'high',
  'dockerfile-unpinned-base-image': 'low',
  'dom-xss-sink': 'high',
  'drizzle-scope-unverified': 'high',
  'drizzle-sql-raw-dynamic': 'critical',
  'error-stack-in-response': 'medium',
  'escape-replace-incomplete': 'medium',
  'express-cookie-auth-missing-csrf': 'high',
  'express-missing-helmet': 'low',
  'frontend-storage-secret-token': 'medium',
  'github-actions-pull-request-target-checkout': 'high',
  'github-actions-script-injection': 'high',
  'github-actions-unpinned-action': 'medium',
  'gitlab-ci-script-injection': 'high',
  'gitlab-ci-unpinned-image': 'low',
  'gitlab-ci-unpinned-include': 'medium',
  'go-exec-command-shell': 'high',
  'go-sql-sprintf-injection': 'high',
  'go-tls-insecure-skip-verify': 'high',
  'graphql-batching-unbounded': 'medium',
  'graphql-introspection-enabled': 'medium',
  'graphql-query-depth-unbounded': 'medium',
  'hardcoded-secret': 'critical',
  'hosting-redirect-external-wildcard': 'medium',
  'insecure-cipher': 'medium',
  'insecure-deserialization': 'critical',
  'insecure-random-for-secret': 'high',
  'java-des-cipher': 'medium',
  'java-objectinputstream-request-deserialization': 'high',
  'java-runtime-exec': 'medium',
  'java-sql-string-concat': 'high',
  'jenkinsfile-credential-interpolation': 'medium',
  'jenkinsfile-script-injection': 'high',
  'js-yaml-unsafe-schema': 'high',
  'jsx-javascript-url': 'high',
  'jwt-decode-for-auth': 'high',
  'jwt-none-algorithm': 'critical',
  'jwt-sign-without-expiry': 'medium',
  'jwt-verify-without-algorithms': 'high',
  'jwt-weak-secret-literal': 'high',
  'knex-raw-dynamic-text': 'critical',
  'knex-scope-unverified': 'high',
  'kubernetes-privileged-container': 'high',
  'kysely-scope-unverified': 'high',
  'kysely-sql-raw-dynamic': 'critical',
  'ldap-filter-injection': 'high',
  'mass-assignment': 'high',
  'mikro-orm-dynamic-query-text': 'critical',
  'mikro-orm-scope-unverified': 'high',
  'mongodb-scope-unverified': 'high',
  'mongoose-scope-unverified': 'high',
  'mysql-dynamic-query-text': 'critical',
  'mysql-object-placeholder-injection': 'high',
  'nest-validation-without-whitelist': 'medium',
  'next-image-any-remote-host': 'medium',
  'nginx-proxy-pass-request-host': 'high',
  'nosql-operator-injection': 'high',
  'open-redirect': 'medium',
  'package-script-remote-code': 'high',
  'package-script-tls-verification-disabled': 'medium',
  'password-hash-in-response': 'high',
  'path-traversal': 'high',
  'pg-dynamic-query-text': 'medium',
  'plaintext-password-storage': 'critical',
  'postmessage-missing-origin-check': 'medium',
  'prisma-operator-injection': 'high',
  'prisma-raw-unsafe-dynamic': 'critical',
  'prisma-scope-unverified': 'high',
  'prototype-pollution': 'high',
  'python-insecure-deserialization': 'high',
  'python-requests-tls-verify-disabled': 'high',
  'python-sqlite-unbound-value': 'medium',
  'python-subprocess-shell-true': 'high',
  'python-unsafe-yaml-load': 'high',
  'raw-content-disposition-filename': 'medium',
  'react-dangerously-set-inner-html': 'high',
  'reflected-xss-response': 'low',
  'regex-catastrophic-backtracking': 'high',
  'regex-from-input': 'medium',
  'request-selected-executable': 'high',
  'rust-command-shell': 'high',
  'rust-reqwest-danger-accept-invalid-certs': 'high',
  'rust-unsafe-raw-pointer-deref': 'medium',
  'secret-compared-non-constant-time': 'medium',
  'secret-in-log': 'high',
  'secret-in-url-query': 'medium',
  'sequelize-dynamic-query-text': 'critical',
  'sequelize-scope-unverified': 'high',
  'server-action-missing-auth': 'high',
  'sqlite-dynamic-query-text': 'critical',
  'ssrf-redirect-bypass': 'high',
  'ssrf-request-url': 'high',
  'storage-object-public-acl': 'high',
  'template-autoescape-disabled': 'medium',
  'template-injection': 'critical',
  'template-javascript-url': 'high',
  'template-raw-html-binding': 'medium',
  'terraform-admin-port-open-to-world': 'high',
  'terraform-database-publicly-accessible': 'high',
  'terraform-hardcoded-credential': 'high',
  'terraform-storage-bucket-public': 'high',
  'terraform-storage-encryption-disabled': 'medium',
  'tls-verification-disabled': 'high',
  'trust-boundary-violation': 'medium',
  'typeorm-dynamic-query-text': 'critical',
  'typeorm-scope-unverified': 'high',
  'upload-client-filename': 'medium',
  'vm-sandbox-escape': 'critical',
  'vue-v-html-unsanitized': 'high',
  'weak-hash': 'medium',
  'weak-password-hash': 'high',
  'web-server-directory-listing': 'medium',
  'web-server-legacy-tls': 'medium',
  'web-server-version-exposed': 'low',
  'webhook-body-without-verification': 'high',
  'xml-external-entities': 'medium',
  'xpath-injection': 'high',
  'zip-slip-extraction': 'high',
};

// Rules the ast-grep polyglot scan reports from polyglot/security. They are syntactic patterns, so
// they are not in ruleInfo, which lists only the TypeScript source rules that --ignore accepts.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const polyglotRules = [
  'csharp-binaryformatter-request-deserialization',
  'csharp-ef-from-sql-raw',
  'csharp-process-start',
  'go-exec-command-shell',
  'go-sql-sprintf-injection',
  'go-tls-insecure-skip-verify',
  'java-des-cipher',
  'java-objectinputstream-request-deserialization',
  'java-runtime-exec',
  'java-sql-string-concat',
  'python-insecure-deserialization',
  'python-requests-tls-verify-disabled',
  'python-sqlite-unbound-value',
  'python-subprocess-shell-true',
  'python-unsafe-yaml-load',
  'rust-command-shell',
  'rust-reqwest-danger-accept-invalid-certs',
  'rust-unsafe-raw-pointer-deref',
];

const securityRules = Object.keys(ruleInfo);
// Findings of these rules count for `--fail-on contract`. None yet; see the security design, open
// question 1.
const contractRules = new Set<string>();

export const movedRules = Object.keys(movedRuleInfo);
export { securityRules, polyglotRules, ruleInfo, impactByRule, contractRules };
