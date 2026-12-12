// committed-secret: credentials in tracked files. Messages name the key and a four-character
// prefix, never the value.
import { testPathKind } from '../../shared/analysis/execution-context.js';
import { isRecord } from '../../shared/system/is-record.js';
import { providerCredentialFormats } from '../provider-credentials.js';
import {
  isDefaultPassword,
  isSecretKey,
  isPlaceholderValue,
  isStrongTemplateSecret,
  looksLikeSampleToken,
  urlCredentials,
  redactedPrefix,
} from './secret-values.js';
import { isEnvFileName } from './project-files.js';
import type { FileFinding, FileFindingBody } from '../types/file-finding.js';

const ruleId = 'committed-secret';
const templateEnvSuffix = /\.(?:example|sample|template|dist)$/i;
// Non-source environment filenames, mocks and fakes also use these markers.
const testEnvironmentName = /(?:^|[._-])(?:test|tests|mock|fake|e2e|emulated)(?:[._-]|$)/i;
// A file that declares itself a local or test environment holds that environment's values.
const developmentEnvironment =
  /^[^\S\r\n\u2028\u2029]*(?:export\s+)?NODE_ENV\s*=\s*["']?(?:local|development|dev|test)["']?\s*(?:#.*)?$/im;
const envLine = /^\s*(?:export\s+)?([A-Za-z_][\w.]*)\s*=(.*)$/;
const localCredentialsReason = 'Default credentials for a local service.';
const testEnvReason = 'Test environment file.';
const developmentEnvReason = 'Local development environment file.';
const googleApiKey = 'Google API key';
const firebaseClientConfig = /^(?:VITE|NEXT_PUBLIC|REACT_APP|PUBLIC)_(?:APP_)?FIREBASE_CONFIG$/;
const firebaseWebReason = 'Firebase Web client configuration. Verify the key is restricted to Firebase services.';

// High-confidence formats only: each has a fixed prefix and a fixed or long random body.
const tokenFormats: Array<{ label: string; pattern: RegExp; isPlaceholder?: (match: string) => boolean }> = [
  { label: 'AWS access key id', pattern: /(?<![A-Za-z0-9])AKIA[0-9A-Z]{16}(?![A-Za-z0-9])/g },
  { label: 'GitHub token', pattern: /(?<![A-Za-z0-9_])gh[pousr]_[A-Za-z0-9]{36,}(?![A-Za-z0-9_])/g },
  { label: 'GitHub token', pattern: /(?<![A-Za-z0-9_])github_pat_[A-Za-z0-9_]{22,}(?![A-Za-z0-9_])/g },
  { label: 'Slack token', pattern: /(?<![A-Za-z0-9])xox[bp]-[0-9A-Za-z-]{10,}/g },
  { label: 'Stripe live secret key', pattern: /(?<![A-Za-z0-9_])sk_live_[0-9A-Za-z]{24,}(?![A-Za-z0-9])/g },
  { label: googleApiKey, pattern: /(?<![A-Za-z0-9_-])AIza[0-9A-Za-z_-]{35}(?![0-9A-Za-z_-])/g },
  ...providerCredentialFormats,
];
// A header alone appears in code that parses keys; a base64 body after it is a real key.
const privateKeyBlock = /-----BEGIN (?:[A-Z]+ )*PRIVATE KEY-----(?:\\r|\\n|\s)*[A-Za-z0-9+/=]{40,}/g;

// The same formats as ERE for `git grep`, which only has to find candidate files; the patterns
// above decide.
const tokenSearchPattern = [
  'AKIA[0-9A-Z]{16}',
  'gh[pousr]_[A-Za-z0-9]{36}',
  'github_pat_[A-Za-z0-9_]{22}',
  'xox[bp]-[0-9A-Za-z-]{10}',
  'sk_live_[0-9A-Za-z]{24}',
  'AIza[0-9A-Za-z_-]{35}',
  '-----BEGIN [A-Z ]*PRIVATE KEY-----',
  ...providerCredentialFormats.map(({ body }) => body),
].join('|');

function tokenFindings(line: string, lineNumber: number, firebaseKey?: string): FileFindingBody[] {
  const found: FileFindingBody[] = [];
  for (const format of tokenFormats) {
    const isPlaceholder = format.isPlaceholder ?? looksLikeSampleToken;
    for (const match of line.matchAll(format.pattern)) {
      if (isPlaceholder(match[0])) continue;
      found.push({
        line: lineNumber,
        column: match.index + 1,
        message: `${format.label} (${redactedPrefix(match[0])}) is stored in a project file.`,
        ...(format.label === googleApiKey && match[0] === firebaseKey && { contextualReason: firebaseWebReason }),
      });
    }
  }
  return found;
}

// A body that ends in "..." is an excerpt shown in documentation, not a usable key.
function isTruncatedExcerpt(text: string, match: RegExpExecArray) {
  return text.startsWith('...', match.index + match[0].length);
}

// The body follows the header on later lines, so this reads the whole text.
function privateKeyFindings(text: string) {
  return [...text.matchAll(privateKeyBlock)]
    .filter((match) => !isTruncatedExcerpt(text, match))
    .map((match) => {
      const before = text.slice(0, match.index);
      return {
        line: before.split('\n').length,
        column: match.index - before.lastIndexOf('\n'),
        message: 'A private key block is stored in a project file.',
      };
    });
}

function unquote(rawValue: string) {
  const trimmed = rawValue.trim();
  const quote = trimmed[0];
  if (quote === '"' || quote === "'") {
    const end = trimmed.indexOf(quote, 1);
    return end === -1 ? trimmed.slice(1) : trimmed.slice(1, end);
  }
  return trimmed.split(/\s#/, 1)[0].trimEnd();
}

function firebaseBrowserApiKey(line: string): string | undefined {
  const entry = envLine.exec(line);
  if (!entry || !firebaseClientConfig.test(entry[1])) return;
  let config: unknown;
  try {
    config = JSON.parse(unquote(entry[2]));
  } catch {
    return;
  }
  if (!isRecord(config)) return;
  const { apiKey, appId, authDomain, projectId } = config;
  if (typeof apiKey !== 'string' || typeof appId !== 'string' || !/^1:\d+:web:[a-f0-9]+$/i.test(appId)) return;
  if (typeof projectId !== 'string' || !/^[a-z0-9-]+$/.test(projectId)) return;
  if (authDomain !== `${projectId}.firebaseapp.com` && authDomain !== `${projectId}.web.app`) return;
  const first = line.indexOf(apiKey);
  if (first !== -1 && first === line.lastIndexOf(apiKey)) return apiKey;
}

function envEntryFinding(
  line: string,
  lineNumber: number,
  fileReason: string | undefined,
  template: boolean,
): FileFindingBody | undefined {
  const match = envLine.exec(line);
  if (!match) return undefined;
  const [, key, rawValue] = match;
  const value = unquote(rawValue);
  const credentials = urlCredentials(value, template);
  const isDefault = credentials?.local || isDefaultPassword(value);
  const contextualReason = isDefault ? localCredentialsReason : fileReason;
  const base = { line: lineNumber, column: 1, ...(contextualReason && { contextualReason }) };
  if (credentials) {
    return { ...base, message: `Tracked env file embeds credentials in "${key}" (starts "${redactedPrefix(value)}").` };
  }
  if (!isSecretKey(key) || (template ? !isStrongTemplateSecret(value, key) : isPlaceholderValue(value, key))) return;
  return { ...base, message: `Tracked env file holds a value for "${key}" (starts "${redactedPrefix(value)}").` };
}

function fileContextReason(baseName: string, text: string, readsEntries: boolean) {
  if (testPathKind(baseName) || testEnvironmentName.test(baseName)) return testEnvReason;
  return readsEntries && developmentEnvironment.test(text) ? developmentEnvReason : undefined;
}

// Provider-format tokens stay at default level in test and dev files: leaked live credentials are
// common there. A Firebase Web configuration can identify its client key, whose API restrictions
// still need review. Env templates only flag provider tokens and strong generic credentials.
function checkSecrets(file: string, text: string): FileFinding[] {
  const baseName = file.split('/').at(-1) ?? '';
  const readsEntries = isEnvFileName(baseName);
  const template = readsEntries && templateEnvSuffix.test(baseName);
  const fileReason = fileContextReason(baseName, text, readsEntries && !template);
  const keyBlocks = privateKeyFindings(text).map((finding) => ({
    ...(fileReason && { contextualReason: fileReason }),
    ...finding,
  }));
  const findings: FileFindingBody[] = [...keyBlocks];
  text.split(/\r?\n/).forEach((line, index) => {
    const firebaseKey = readsEntries && !template && line.includes('AIza') ? firebaseBrowserApiKey(line) : undefined;
    const tokens = tokenFindings(line, index + 1, firebaseKey);
    if (tokens.length) return findings.push(...tokens);
    const entry = readsEntries && envEntryFinding(line, index + 1, fileReason, template);
    if (entry) findings.push(entry);
  });
  return findings.map((finding) => ({ ruleId, ...finding }));
}

export { checkSecrets, tokenSearchPattern };
