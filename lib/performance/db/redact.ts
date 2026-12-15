import { isIPv6 } from 'node:net';
import { escapeRegExp } from '../../shared/system/text-helpers.js';
import type { Redactor } from '../types/db-connection.js';

interface RedactorSecrets {
  url?: string;
  user?: string;
  password?: string;
  hosts?: readonly string[];
  extra?: readonly string[];
}

interface SafeError {
  code: string | undefined;
  message: string;
}

interface ParsedConnectionUrl {
  scheme: string;
  user: string;
  rawUserInfo: string;
  password: string;
  querySecrets: string[];
  hosts: string[];
  database: string;
}

const replacement = '[redacted]';
// Socket errors print the resolved address, which is the host in another form.
const socketErrorTarget = /\b((?:connect|getaddrinfo|querySrv|queryTxt)\s+E[A-Z]+)\s+\S+/g;
const ipv4Address = /\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b/g;
const bracketedIpv6Address = /\[[0-9a-fA-F:.]+\](?::\d+)?/g;
const bareIpv6Candidate = /(?<![\w:])[a-f\d]*:[a-f\d:]+(?:\.\d+){0,3}(?:%[\w-]+)?/gi;
const minimumLabelsForParentDomain = 3;
const minimumSubstringSecretLength = 4;

function forms(value: string | undefined): string[] {
  if (typeof value !== 'string' || value === '') return [];
  const variants = new Set([value]);
  try {
    variants.add(decodeURIComponent(value));
  } catch {
    // A malformed escape cannot be decoded; the raw form is still redacted.
  }
  variants.add(encodeURIComponent(value));
  return [...variants].filter(Boolean);
}

// SRV and cluster hosts resolve to sibling names (shard-00-00.abc.mongodb.net), so the parent
// domain is secret too.
function hostForms(host: string): string[] {
  const values = forms(host);
  const labels = host.split('.');
  if (labels.length >= minimumLabelsForParentDomain && !/^\d+$/.test(labels.at(-1) ?? '')) {
    values.push(...forms(labels.slice(1).join('.')));
  }
  return values;
}

function longestFirst(values: Iterable<string>) {
  return [...new Set(values)].sort((left, right) => right.length - left.length);
}

function wholeTokenPattern(secret: string, flags: string) {
  return new RegExp(`(?<![A-Za-z0-9_])${escapeRegExp(secret)}(?![A-Za-z0-9_])`, flags);
}

function createRedactor({ url, user, password, hosts = [], extra = [] }: RedactorSecrets = {}): Redactor {
  // Longest first, so a password containing the user name is removed whole.
  const hidden = longestFirst([...forms(url), ...forms(password), ...extra.flatMap(forms)]);
  // The user name and hosts are ordinary words (`postgres`, `localhost`), so they are replaced as
  // whole tokens: inside other words they are not the secret and would garble the message.
  const named = longestFirst([...forms(user), ...hosts.flatMap(hostForms)]);
  const substringPatterns = hidden
    .filter((secret) => secret.length >= minimumSubstringSecretLength)
    .map((secret) => new RegExp(escapeRegExp(secret), 'gi'));
  const longTokens = named
    .filter((secret) => secret.length >= minimumSubstringSecretLength)
    .map((secret) => wholeTokenPattern(secret, 'gi'));
  // Very short values (user `u`, host `db`) are replaced only as whole tokens: replacing every
  // letter would garble the message and reveal the value by the pattern of the gaps.
  const shortTokens = longestFirst([...hidden, ...named])
    .filter((secret) => secret.length < minimumSubstringSecretLength)
    .map((secret) => wholeTokenPattern(secret, 'gi'));
  return function redact(text: unknown): string {
    let result = String(text ?? '');
    for (const pattern of substringPatterns) result = result.replaceAll(pattern, replacement);
    for (const token of longTokens) result = result.replaceAll(token, replacement);
    for (const token of shortTokens) result = result.replace(token, replacement);
    return result
      .replaceAll(socketErrorTarget, `$1 ${replacement}`)
      .replaceAll(bracketedIpv6Address, replacement)
      .replaceAll(bareIpv6Candidate, (candidate) => (isIPv6(candidate) ? replacement : candidate))
      .replaceAll(ipv4Address, replacement);
  };
}

// Only the code and the redacted message leave this module: never the stack or the driver's
// connection object.
function errorField(error: unknown, field: 'code' | 'message'): unknown {
  if (typeof error !== 'object' || error === null) return undefined;
  if (field === 'code') return 'code' in error ? error.code : undefined;
  return 'message' in error ? error.message : undefined;
}

function safeError(error: unknown, redact: Redactor): SafeError {
  const rawCode = errorField(error, 'code');
  const code = typeof rawCode === 'string' || typeof rawCode === 'number' ? String(rawCode) : undefined;
  const message = redact(errorField(error, 'message') ?? String(error));
  return { code: code === undefined ? undefined : redact(code), message };
}

function describeError(error: unknown, redact: Redactor): string {
  const { code, message } = safeError(error, redact);
  // Node fs errors already start with their code ("ENOENT: no such file ...").
  return code && !message.startsWith(code) ? `${code}: ${message}` : message;
}

const secretOption =
  /^(?:password|passwd|pwd|sslpassword|token|access_token|authToken|awsSessionToken|api_key|secret)$/i;

function querySecrets(query: string): string[] {
  const secrets: string[] = [];
  for (const option of query.split('&')) {
    const separator = option.indexOf('=');
    if (separator < 0) continue;
    for (const [name, value] of new URLSearchParams(option)) {
      if (secretOption.test(name)) secrets.push(option.slice(separator + 1), value);
    }
  }
  return secrets;
}

function beforeConnectionOptions(rest: string): string {
  // Bare question marks can occur in credentials. Exclude query values, which may themselves contain '@'.
  const optionStart = rest.search(/\?[^?/@&=]*[&=]/);
  if (optionStart === -1) return rest;
  const prefix = rest.slice(0, optionStart);
  // Before the first slash, the last @ can delimit credentials even after a numeric password prefix.
  if (!prefix.startsWith('[') && /^[^:/@?,]+:[^/@?,]*$/.test(prefix)) {
    const slash = rest.indexOf('/');
    const authority = slash === -1 ? rest : rest.slice(0, slash);
    const at = authority.lastIndexOf('@');
    if (at > optionStart) return authority.slice(0, at + 1);
  }
  return prefix;
}

// Parses scheme://user:password@host1:port,host2/db?options without WHATWG URL, which rejects
// multi-host strings.
function parseConnectionUrl(url: string | undefined): ParsedConnectionUrl | undefined {
  const match = /^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/(.*)$/s.exec(url ?? '');
  if (!match) return;
  const [, scheme, rest] = match;
  const beforeOptions = beforeConnectionOptions(rest);
  // Unencoded passwords may contain `@` or `/`, host lists contain neither, and database paths may
  // contain `@`. When an `@` comes before the first `/`, the last such `@` ends the user info and
  // later ones belong to the path; otherwise the `/` sits in the password and the last `@` overall
  // ends it.
  const firstSlash = beforeOptions.indexOf('/');
  const authorityAt = (firstSlash === -1 ? beforeOptions : beforeOptions.slice(0, firstSlash)).lastIndexOf('@');
  const at = authorityAt === -1 ? beforeOptions.lastIndexOf('@') : authorityAt;
  const userInfo = at === -1 ? '' : rest.slice(0, at);
  const queryStart = rest.indexOf('?', at + 1);
  const afterUserInfo = rest.slice(at + 1, queryStart === -1 ? undefined : queryStart);
  const pathStart = afterUserInfo.indexOf('/');
  const hostList = pathStart === -1 ? afterUserInfo : afterUserInfo.slice(0, pathStart);
  const pathname = pathStart === -1 ? '' : afterUserInfo.slice(pathStart + 1);
  const colon = userInfo.indexOf(':');
  const decode = (value: string): string => {
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  };
  const hosts = hostList
    .split(',')
    .map((entry) => /^\[([^\]]*)\]/.exec(entry)?.[1] ?? entry.replace(/:\d*$/, ''))
    .filter(Boolean);
  const secrets = queryStart === -1 ? [] : querySecrets(rest.slice(queryStart + 1));
  // A host:port followed by a query containing @ is ambiguous with an unescaped password.
  // Redact the host and option values under both interpretations.
  const ambiguous = /^([^:/@?,]+):\d+\?/.exec(userInfo);
  if (ambiguous) secrets.push(ambiguous[1], ...querySecrets(rest.slice(userInfo.indexOf('?') + 1)));
  return {
    scheme: scheme.toLowerCase(),
    user: decode(colon === -1 ? userInfo : userInfo.slice(0, colon)),
    rawUserInfo: userInfo,
    password: colon === -1 ? '' : decode(userInfo.slice(colon + 1)),
    querySecrets: secrets,
    hosts,
    database: decode(pathname.split('/')[0] ?? ''),
  };
}

export { createRedactor, safeError, describeError, parseConnectionUrl };
