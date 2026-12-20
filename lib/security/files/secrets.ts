// committed-secret: credentials in tracked files. Messages name the key and, for a recognized
// provider token, its public type marker; never a character of any other value.
import { testPathKind } from '../../shared/analysis/execution-context.js';
import { isRecord } from '../../shared/system/is-record.js';
import {
  providerCredentialFormats,
  providerCredentialMarker,
  googleApiKeyLabel,
  linesAround,
} from '../provider-credentials.js';
import { isSampleCredentialPath } from '../sample-credential-path.js';
import { completePrivateKeyEvidence, providerTokenEvidence } from '../../shared/review-first-rules.js';
import { bindingNameBefore, isCompletePrivateKeyAt, isPlaceholderBindingName } from '../private-key-body.js';
import {
  isDefaultPassword,
  isSecretKey,
  isPlaceholderValue,
  isStrongTemplateSecret,
  urlCredentials,
  redactedValueNote,
  withheldPrefix,
} from './secret-values.js';
import { isEnvFileName } from './project-files.js';
import type { FileFinding, FileFindingBody } from '../types/file-finding.js';

const ruleId = 'committed-secret';
// `.env.example` and also `.env.example.development`, a template for one environment.
const templateEnvSuffix = /\.(?:example|sample|template|dist)(?:\.[a-z]+)?$/i;
// Secrets the application generates for itself; a template ships a sample that every install replaces.
const appGeneratedSecretKey =
  /^(?:(?:[A-Z0-9]+_)?ENCRYPTION_(?:KEY|SECRET)|(?:BETTER_|NEXT)?AUTH_SECRET|(?:JWT|SESSION|COOKIE|APP)_SECRET|SECRET_KEY_BASE|KEY_VAULTS_SECRET)$/i;
const sampleValueComment =
  /\b(?:sample|example|placeholder|dummy|(?:change|replace) (?:this|me|it)|never (?:be )?used? (?:in|for) production|not for production|(?:for )?(?:local )?(?:development|dev) only)\b/i;
const templateSampleReason = 'Sample value in an example env file that each install replaces.';
// A key for a localhost certificate serves the local dev server only.
const localhostCertificateName = /^localhost(?:[._-][\w.-]*)?\.(?:pem|key)$/i;
const localhostCertificateReason = 'Private key of a localhost development certificate.';
// Non-source environment filenames, mocks and fakes also use these markers.
const testEnvironmentName = /(?:^|[._-])(?:test|tests|mock|fake|e2e|emulated)(?:[._-]|$)/i;
// A file that declares itself a local or test environment holds that environment's values.
const developmentEnvironment =
  /^[^\S\r\n\u2028\u2029]*(?:export\s+)?NODE_ENV\s*=\s*["']?(?:local|development|dev|test)["']?\s*(?:#.*)?$/im;
const envLine = /^\s*(?:export\s+)?([A-Za-z_][\w.]*)\s*=(.*)$/;
const localCredentialsReason = 'Default credentials for a local service.';
const testEnvReason = 'Test environment file.';
const developmentEnvReason = 'Local development environment file.';
const firebaseClientConfig = /^(?:VITE|NEXT_PUBLIC|REACT_APP|PUBLIC)_(?:APP_)?FIREBASE_CONFIG$/;
const firebaseWebReason = 'Firebase Web client configuration. Verify the key is restricted to Firebase services.';

// A header alone appears in code that parses keys; a base64 body after it is a real key. An
// OpenPGP block can put armor headers (`Version: …`) and a blank line before its body.
const privateKeyBlock =
  /-----BEGIN (?:[A-Z]+ )*PRIVATE KEY(?: BLOCK)?-----(?:\\r|\\n|\s)*(?:[A-Za-z-]+: [^\n]*\n(?:\\r|\\n|\s)*)*[A-Za-z0-9+/=]{40,}/g;

// The shared provider formats as ERE for `git grep`, which only has to find candidate files; the
// patterns decide.
const tokenSearchPattern = [
  '-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----',
  ...providerCredentialFormats.map(({ body }) => body),
].join('|');

function tokenFindings(
  line: string,
  lineNumber: number,
  nearby: () => string,
  confirmable: boolean,
  firebaseKey?: string,
): FileFindingBody[] {
  // Most lines hold no provider marker; one combined test spares them a scan per format.
  if (!providerCredentialMarker.test(line)) return [];
  const found: FileFindingBody[] = [];
  for (const format of providerCredentialFormats) {
    for (const match of line.matchAll(format.pattern)) {
      if (format.isPlaceholder(match[0]) || !format.hasContext(nearby)) continue;
      const marker = format.markerPattern.exec(match[0])?.[0] ?? '';
      found.push({
        line: lineNumber,
        column: match.index + 1,
        message: `${format.label} (${marker}${withheldPrefix}) is stored in a project file.`,
        ...(format.label === googleApiKeyLabel && match[0] === firebaseKey
          ? { contextualReason: firebaseWebReason }
          : confirmable && format.confirmable
            ? { confidence: 'confirmed', confidenceReason: providerTokenEvidence }
            : {}),
      });
    }
  }
  return found;
}

// A body that ends in "..." is an excerpt shown in documentation, not a usable key.
function isTruncatedExcerpt(text: string, match: RegExpExecArray) {
  return text.startsWith('...', match.index + match[0].length);
}

// The body follows the header on later lines, so this reads the whole text. The line number runs
// forward from the previous match, so many blocks do not rescan the text from its start.
function privateKeyFindings(text: string, confirmable: boolean) {
  let line = 1;
  let lineStart = 0;
  let scanned = 0;
  return [...text.matchAll(privateKeyBlock)]
    .filter((match) => !isTruncatedExcerpt(text, match))
    .map((match) => {
      for (
        let index = text.indexOf('\n', scanned);
        index !== -1 && index < match.index;
        index = text.indexOf('\n', index + 1)
      ) {
        line++;
        lineStart = index + 1;
      }
      scanned = match.index;
      // The text before the block on its line holds the name it is bound to, such as `const keyPlaceholder = "`;
      // other keys on that line (`{ stakeholder: 0, privateKey: "`) say nothing about the block.
      const bindingName = bindingNameBefore(text.slice(lineStart, match.index));
      const confirmed =
        confirmable &&
        isCompletePrivateKeyAt(text, match.index) &&
        !(bindingName && isPlaceholderBindingName(bindingName));
      return {
        line,
        column: match.index - lineStart + 1,
        message: 'A private key block is stored in a project file.',
        ...(confirmed && { confidence: 'confirmed' as const, confidenceReason: completePrivateKeyEvidence }),
      };
    });
}

function unquote(rawValue: string) {
  const trimmed = rawValue.trim();
  const quote = trimmed[0];
  if (quote === '"' || quote === "'") {
    let value = '';
    for (let index = 1; index < trimmed.length; index++) {
      if (trimmed[index] === quote) break;
      if (trimmed[index] === '\\' && (trimmed[index + 1] === quote || trimmed[index + 1] === '\\')) index++;
      value += trimmed[index];
    }
    return value;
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

// The comment block of the entry's paragraph: comment lines above it, through other entries, up to a blank line.
function paragraphComments(lines: readonly string[], index: number): string {
  const comments: string[] = [];
  for (let above = index - 1; above >= 0 && lines[above].trim(); above--) {
    if (lines[above].trimStart().startsWith('#')) comments.push(lines[above]);
  }
  return comments.join('\n');
}

// In a template, an app-generated secret or a value its comment calls a sample is replaced on every install.
function templateSampleEntry(key: string, lines: readonly string[], index: number): boolean {
  return appGeneratedSecretKey.test(key) || sampleValueComment.test(paragraphComments(lines, index));
}

function envEntryFinding(
  lines: readonly string[],
  index: number,
  fileReason: string | undefined,
  template: boolean,
): FileFindingBody | undefined {
  const line = lines[index];
  const lineNumber = index + 1;
  const match = envLine.exec(line);
  if (!match) return undefined;
  const [, key, rawValue] = match;
  const value = unquote(rawValue);
  const credentials = urlCredentials(value, template);
  const isDefault = credentials?.local || isDefaultPassword(value);
  const sample = template && !isDefault && templateSampleEntry(key, lines, index);
  const contextualReason = isDefault ? localCredentialsReason : sample ? templateSampleReason : fileReason;
  const base = { line: lineNumber, column: 1, ...(contextualReason && { contextualReason }) };
  if (credentials) {
    return { ...base, message: `Tracked env file embeds credentials in "${key}" (${redactedValueNote(value)}).` };
  }
  if (!isSecretKey(key) || (template ? !isStrongTemplateSecret(value, key) : isPlaceholderValue(value, key))) return;
  return { ...base, message: `Tracked env file holds a value for "${key}" (${redactedValueNote(value)}).` };
}

function fileContextReason(baseName: string, text: string, readsEntries: boolean) {
  if (testPathKind(baseName) || testEnvironmentName.test(baseName)) return testEnvReason;
  return readsEntries && developmentEnvironment.test(text) ? developmentEnvReason : undefined;
}

// Provider-format tokens stay at default level in test and dev files: leaked live credentials are
// common there. A Firebase Web configuration can identify its client key, whose API restrictions
// still need review. Env templates only flag provider tokens and strong generic credentials.
// samplePath is the file's repository-relative path (see sample-credential-path.ts); it defaults to `file`.
function checkSecrets(file: string, text: string, samplePath = file): FileFinding[] {
  const baseName = file.split('/').at(-1) ?? '';
  const readsEntries = isEnvFileName(baseName);
  const template = readsEntries && templateEnvSuffix.test(baseName);
  const fileReason = fileContextReason(baseName, text, readsEntries && !template);
  // A credential in an example, demo, test or fixture file is still reported but not confirmed.
  const confirmable = !isSampleCredentialPath(samplePath);
  const localhostCertificate = localhostCertificateName.test(baseName);
  const keyReason = fileReason ?? (localhostCertificate ? localhostCertificateReason : undefined);
  const keyBlocks = privateKeyFindings(text, confirmable && !localhostCertificate).map((finding) => ({
    ...(keyReason && { contextualReason: keyReason }),
    ...finding,
  }));
  const findings: FileFindingBody[] = [...keyBlocks];
  const lines = text.split(/\r?\n/);
  lines.forEach((line, index) => {
    const firebaseKey = readsEntries && !template && line.includes('AIza') ? firebaseBrowserApiKey(line) : undefined;
    const tokens = tokenFindings(line, index + 1, () => linesAround(lines, index), confirmable, firebaseKey);
    if (tokens.length) return findings.push(...tokens);
    const entry = readsEntries && envEntryFinding(lines, index, fileReason, template);
    if (entry) findings.push(entry);
  });
  return findings.map((finding) => ({ ruleId, ...finding }));
}

export { checkSecrets, tokenSearchPattern };
