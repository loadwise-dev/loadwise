// Triage excerpts end up in saved reports, CI artifacts and agent conversations, so they must never carry a value
// the security scanner itself redacts: credential findings and sensitive files get no excerpt at all, and any other
// excerpt line the scan flagged as a credential, or that looks like it holds one, is replaced. When in doubt a line
// is hidden: a redacted line costs some context, a leaked one cannot be taken back.
import path from 'node:path';
import { providerCredentialMarker } from '../provider-credentials.js';

// Rules whose flagged line is the credential itself.
const credentialRules = new Set([
  'client-env-secret-exposed',
  'committed-secret',
  'compose-hardcoded-secret',
  'dockerfile-secret-in-build',
  'hardcoded-secret',
  'jenkinsfile-credential-interpolation',
  'jwt-weak-secret-literal',
  'terraform-hardcoded-credential',
]);
const sensitiveFileName =
  /^(?:\.env(?:\..+)?|\.npmrc|\.pypirc|\.netrc|\.htpasswd|credentials(?:\.json)?|id_(?:rsa|dsa|ecdsa|ed25519))$|\.(?:pem|key|p12|pfx|jks|keystore|ppk|tfvars)$/i;
// A credential-like name assigned a value, quoted or not (`.env`, YAML, compose, properties, shell `export`).
const secretAssignment =
  /(?:secret|pass(?:w(?:or)?d|phrase)?(?![a-z])|pwd|token|api[_-]?key|private[_-]?key|(?:signing|hmac|encryption|master|access|client)[_-]?key|credential|auth)[\w-]*["'`]?\s*[:=]\s*(?:(["'`])|([^"'`\s]{6,}))/gi;
// Unquoted values that are code rather than a literal: a call, a variable reference or a type annotation.
const codeValue =
  /^(?:\$|process\.env\b|os\.environ\b|[\w$.]*\(|(?:string|number|boolean|undefined|null|unknown|any|never)\b[;,)]?$)/;
// Password-only Redis URLs have an empty username.
const urlCredentials = /\/\/[^\s/:@]*:[^\s/@]+@/;
const keyMaterialLine = /^[\s"'`]*[A-Za-z0-9+/=_-]{40,}[\s"'`,;]*$/;
// A long base64 or hex run with letters and digits anywhere in a line, such as a key under an unknown name. Paths
// start with a slash or dot, so a long route does not count.
const keyMaterialToken = /(?<![\w+/=.-])(?=[\w+/=-]*\d)(?=[\w+/=-]*[A-Za-z])[A-Za-z0-9+=_-][\w+/=-]{39,}(?![\w+/=-])/;
const privateKeyBegin = /-----BEGIN [A-Z ]*PRIVATE KEY/;
const privateKeyEnd = /-----END [A-Z ]*PRIVATE KEY/;
const redactedLine = '<redacted: possible credential>';

/** Why a finding's excerpt is withheld entirely, or undefined when a redacted excerpt is safe to show. */
function withheldExcerptReason(ruleId: string, file: string): string | undefined {
  if (credentialRules.has(ruleId)) return 'Excerpt withheld: the flagged line holds a credential.';
  if (sensitiveFileName.test(path.win32.basename(file))) return 'Excerpt withheld: the file holds credentials.';
  return undefined;
}

function assignsSecretValue(line: string): boolean {
  for (const [, quote, value] of line.matchAll(secretAssignment)) if (quote || !codeValue.test(value)) return true;
  return false;
}

function looksLikeCredential(line: string): boolean {
  return (
    providerCredentialMarker.test(line) ||
    assignsSecretValue(line) ||
    urlCredentials.test(line) ||
    keyMaterialLine.test(line) ||
    keyMaterialToken.test(line)
  );
}

// A window that starts inside a private key block shows its END line without the BEGIN line; every line before
// that END is key material, short last lines included.
function keyBlockOpenAtStart(lines: readonly string[]): boolean {
  for (const line of lines) {
    if (privateKeyBegin.test(line)) return false;
    if (privateKeyEnd.test(line)) return true;
  }
  return false;
}

/**
 * Replaces every line that may hold a credential, including the whole body of a private key block, and every line
 * the scan flagged under a credential rule. `flaggedLines` holds file line numbers; `startLine` is the first line's.
 */
function redactExcerpt(
  lines: readonly string[],
  startLine = 1,
  flaggedLines: ReadonlySet<number> = new Set(),
): string[] {
  let insideKeyBlock = keyBlockOpenAtStart(lines);
  return lines.map((line, index) => {
    if (privateKeyBegin.test(line)) insideKeyBlock = true;
    const redact = insideKeyBlock || flaggedLines.has(startLine + index) || looksLikeCredential(line);
    if (privateKeyEnd.test(line)) insideKeyBlock = false;
    return redact ? redactedLine : line;
  });
}

function isCredentialRule(ruleId: string): boolean {
  return credentialRules.has(ruleId);
}

export { isCredentialRule, redactExcerpt, redactedLine, withheldExcerptReason };
