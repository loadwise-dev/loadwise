// What counts as a secret-looking key and a real (non-placeholder) value, shared by .env,
// Dockerfile and compose checks.
import { shannonEntropy } from '../credential-entropy.js';
import { providerTypeMarker } from '../../shared/provider-credentials.js';

const secretWords = new Set([
  'SECRET',
  'TOKEN',
  'PASSWORD',
  'PASSWD',
  'PASS',
  'PASSPHRASE',
  'PWD',
  'APIKEY',
  'CREDENTIALS',
]);
const secretWordPairs = new Set([
  'API_KEY',
  'PRIVATE_KEY',
  'ACCESS_KEY',
  'SECRET_KEY',
  'ENCRYPTION_KEY',
  'SIGNING_KEY',
  'APP_KEY',
  'MASTER_KEY',
]);
// `JWT_SECRET2` names the same kind of value as `JWT_SECRET`.
function withoutTrailingDigits(word: string) {
  let end = word.length;
  while (end > 0 && /\d/.test(word[end - 1])) end--;
  return word.slice(0, end);
}
// A trailing word like these means the key holds a setting about a secret, not the secret itself.
const settingSuffixes = new Set([
  'ALGORITHM',
  'AUDIENCE',
  'DURATION',
  'ENABLED',
  'EXPIRATION',
  'EXPIRES',
  'EXPIRY',
  'FILE',
  'HEADER',
  'ISSUER',
  'LENGTH',
  'MAX',
  'MIN',
  'MS',
  'NAME',
  'PATH',
  'PREFIX',
  'REGEX',
  'SECONDS',
  'TTL',
  'TYPE',
]);
// Frameworks ship these variables to the browser on purpose.
const publicPrefix = /^(?:NEXT_PUBLIC|NUXT_PUBLIC|EXPO_PUBLIC|VITE|REACT_APP|PUBLIC)_/;
const minimumSecretLength = 8;
const placeholderPattern =
  /change.?me|example|sample|dummy|fake|placeholder|your[-_ ]|<[^<>]*>|\$\{|\$\(|\{\{|\*{3}|\.{3}|here$|(?:^|[-_])unused$/i;
// Short markers that a random token can also contain by chance, so they count only in readable text.
const readablePlaceholderPattern = /xxx|todo|replace|insert|(?:^|[^a-z])(?:test|testing|dev)(?:[^a-z]|$)/i;
// References point at a secret stored elsewhere; op://, vault://, aws-sm://, gcp-sm://,
// azure-kv://, kms:// and AWS secret/KMS ARNs are secret-manager references.
const secretReference =
  /^(?:\$|\.\/|file:|(?:op|vault|aws-sm|gcp-sm|sm|azure-kv|kms):\/\/|arn:aws:(?:secretsmanager|kms):)/i;
// An absolute path has a second segment or a file extension, and no base64 padding or `+`.
const absolutePathShape = /^\/(?=[^+=]*$)(?:.*\/|.*\.\w+$)/;
// Random tokens mix upper case, lower case and digits and use most of the characters available to
// them; words and paths do neither. The entropy ceiling is the base64 alphabet, so long random
// values are not held to more distinct characters than they can have.
const mixedCharacterClasses = [/[A-Z]/, /[a-z]/, /\d/];
const randomEntropyShare = 0.85;
const base64AlphabetSize = 64;
const literalWords =
  /^(?:none|null|undefined|empty|secret|password|passwd|pass|pwd|pw|user|username|token|admin|default|true|false|\d+)$/i;
const localHosts = new Set(['localhost', '127.0.0.1', '0.0.0.0', '[::1]']);
const defaultPasswords = new Set([
  'postgres',
  'password',
  'root',
  'admin',
  'mysql',
  'mongo',
  'redis',
  'guest',
  'secret',
]);
const credentialedUrl = /^[a-z][a-z0-9+.-]*:\/\/([^:@/\s]+):([^@\s/]+)@(\[[^\]\s]+\]|[^/:?#\s]+)/i;

// Well-known development passwords such as postgres or testpass: worth a note, not an exposed
// production secret.
function isDefaultPassword(value: string) {
  return defaultPasswords.has(value.toLowerCase()) || /^(?:test|dev|demo)\w{0,8}$/i.test(value);
}

function isSecretKey(key: string) {
  const upper = key.toUpperCase();
  if (publicPrefix.test(upper)) return false;
  const words = upper
    .split(/[^A-Z0-9]+/)
    .map(withoutTrailingDigits)
    .filter(Boolean);
  if (settingSuffixes.has(words.at(-1) ?? '')) return false;
  return words.some((word, index) => secretWords.has(word) || secretWordPairs.has(`${word}_${words[index + 1]}`));
}

function stripKey(text: string) {
  return text.toLowerCase().replaceAll(/[^a-z0-9]/g, '');
}

function isReadableText(value: string) {
  if (!mixedCharacterClasses.every((characterClass) => characterClass.test(value))) return true;
  const ceiling = Math.log2(Math.min(value.length, base64AlphabetSize));
  return shannonEntropy(value) < ceiling * randomEntropyShare;
}

// A placeholder at any length: the length floor is left to the caller.
function isPlaceholderText(trimmed: string, key: string) {
  if (placeholderPattern.test(trimmed) || literalWords.test(trimmed)) return true;
  if (readablePlaceholderPattern.test(trimmed) && isReadableText(trimmed)) return true;
  // A file path points at a secret stored elsewhere.
  if (secretReference.test(trimmed) || (absolutePathShape.test(trimmed) && isReadableText(trimmed))) return true;
  return key !== '' && stripKey(trimmed) === stripKey(key);
}

function isPlaceholderValue(value: string, key = '') {
  const trimmed = value.trim();
  return trimmed.length < minimumSecretLength || isPlaceholderText(trimmed, key);
}

// Templates commonly contain illustrative values. Require substantially more evidence than a secret-like key.
const minimumTemplateSecretLength = 24;
const randomTextEntropy = 4.3;
const hexEntropy = 3.5;
const sampleSequences = ['0123456789abcdef', 'abcdefghijklmnopqrstuvwxyz', '0123456789'];

function isSequentialSample(value: string): boolean {
  const lower = value.toLowerCase();
  return sampleSequences.some((sequence) => {
    const start = sequence.indexOf(lower[0]);
    if (start < 0) return false;
    const repeated = sequence.repeat(Math.ceil((start + lower.length) / sequence.length));
    return repeated.startsWith(lower, start);
  });
}

function isStrongTemplateSecret(value: string, key = ''): boolean {
  if (
    value.length < minimumTemplateSecretLength ||
    /\s|:\/\//.test(value) ||
    isPlaceholderValue(value, key) ||
    isSequentialSample(value)
  )
    return false;
  if (/^[0-9a-f]{32,}$/i.test(value)) return shannonEntropy(value) >= hexEntropy;
  return shannonEntropy(value) >= randomTextEntropy;
}

// { local } for a URL that embeds a non-placeholder password; local is true for default credentials
// on a local host. A password for a remote host is exposed at any length.
function urlCredentials(value: string, strongOnly = false): { local: boolean } | undefined {
  const match = credentialedUrl.exec(value.trim());
  if (!match) return undefined;
  const [, user, password, host] = match;
  const knownDefault = isDefaultPassword(password);
  const localHost = localHosts.has(host.toLowerCase());
  const placeholder = localHost ? isPlaceholderValue(password) : isPlaceholderText(password.trim(), '');
  if (strongOnly ? !isStrongTemplateSecret(password) : !knownDefault && placeholder) return;
  return { local: !strongOnly && localHost && (knownDefault || user === password) };
}

// Finding messages reach SARIF, JSON reports, baselines and the scan cache, so they never carry a
// character of the value itself. Only a recognized provider token shows its public type marker.
const withheldPrefix = '…';

function redactedValueNote(value: string) {
  const marker = providerTypeMarker(value);
  return marker === undefined ? `${value.length} characters` : `starts "${marker}${withheldPrefix}"`;
}

export {
  isDefaultPassword,
  isSecretKey,
  isPlaceholderValue,
  isStrongTemplateSecret,
  urlCredentials,
  redactedValueNote,
  withheldPrefix,
};
