// The one table of provider token formats, shared by the tracked-file scanner and the source-code
// scanner. Each entry has a fixed public `marker` (the token type, safe to show in a finding) and an
// ERE-safe `body` for the Git candidate scan.
// PostHog emits private keys with a base57 encoding of 35 bytes. Current production PyPI v2
// macaroons include the encoded location header and use a base64url body. OpenAI project keys and
// Anthropic keys are long base64url strings, so their length ranges are bounded to reject prose. Legacy
// OpenAI keys carry the base64 of "OpenAI" (T3BlbkFJ) at a fixed offset. A Twilio API key is SK and 32 hex
// digits of either case, a shape any hex digest can take, so it counts only with a Twilio word or account SID nearby.
const googleApiKeyLabel = 'Google API key';
const tokenBoundary = '[A-Za-z0-9_-]';
const alphanumericBoundary = '[A-Za-z0-9]';
const nameBoundary = '[A-Za-z0-9_]';

type ProviderFormat = {
  label: string;
  marker: string;
  body: string;
  boundary?: string;
  // Both scanners also reject sample-looking tokens of this format (see looksLikeSampleToken).
  strictSample?: boolean;
  // Required within contextLineRadius lines of the token, for formats whose body alone is too common.
  context?: RegExp;
  // The value names a credential but is not itself secret (a Twilio API key SID), so its format never confirms it.
  identifier?: boolean;
};

const contextLineRadius = 3;
const twilioContext = /[Tt]wilio|TWILIO|(?<![A-Za-z0-9])AC[0-9a-fA-F]{32}(?![A-Za-z0-9])/;

const formats: ProviderFormat[] = [
  { label: 'PostHog personal API key', marker: 'phx_', body: 'phx_[2-9A-HJ-NP-Za-km-z]{48,49}' },
  { label: 'PostHog project secret key', marker: 'phs_', body: 'phs_[2-9A-HJ-NP-Za-km-z]{48,49}' },
  {
    label: 'PyPI API token',
    marker: 'pypi-AgEIcHlwaS5vcmc',
    body: 'pypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{48,}={0,2}',
  },
  {
    label: 'AWS access key id',
    marker: 'AKIA',
    body: 'AKIA[0-9A-Z]{16}',
    boundary: alphanumericBoundary,
    strictSample: true,
  },
  {
    label: 'AWS temporary access key id',
    marker: 'ASIA',
    body: 'ASIA[0-9A-Z]{16}',
    boundary: alphanumericBoundary,
    strictSample: true,
  },
  {
    label: 'GitHub token',
    marker: 'gh[pousr]_',
    body: 'gh[pousr]_[A-Za-z0-9]{36,}',
    boundary: nameBoundary,
    strictSample: true,
  },
  {
    label: 'GitHub token',
    marker: 'github_pat_',
    body: 'github_pat_[A-Za-z0-9_]{22,}',
    boundary: nameBoundary,
    strictSample: true,
  },
  {
    label: 'Slack token',
    marker: 'xox[baprs]-',
    body: 'xox[baprs]-[0-9A-Za-z-]{10,}',
    boundary: alphanumericBoundary,
    strictSample: true,
  },
  {
    label: 'Stripe live secret key',
    marker: 'sk_live_',
    body: 'sk_live_[0-9A-Za-z]{24,}',
    boundary: alphanumericBoundary,
    strictSample: true,
  },
  {
    label: 'Stripe restricted live key',
    marker: 'rk_live_',
    body: 'rk_live_[0-9A-Za-z]{24,}',
    boundary: alphanumericBoundary,
    strictSample: true,
  },
  { label: googleApiKeyLabel, marker: 'AIza', body: 'AIza[0-9A-Za-z_-]{35}', strictSample: true },
  { label: 'SendGrid API key', marker: 'SG\\.', body: 'SG\\.[A-Za-z0-9_-]{16,}\\.[A-Za-z0-9_-]{16,}' },
  { label: 'GitLab personal access token', marker: 'glpat-', body: 'glpat-[A-Za-z0-9_-]{20,}' },
  { label: 'Stripe webhook signing secret', marker: 'whsec_', body: 'whsec_[A-Za-z0-9]{16,}' },
  { label: 'npm access token', marker: 'npm_', body: 'npm_[A-Za-z0-9]{36}' },
  { label: 'OpenAI project API key', marker: 'sk-proj-', body: 'sk-proj-[A-Za-z0-9_-]{40,200}' },
  { label: 'OpenAI API key', marker: 'sk-', body: 'sk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}' },
  {
    label: 'Twilio API key',
    marker: 'SK',
    body: 'SK[0-9a-fA-F]{32}',
    boundary: alphanumericBoundary,
    strictSample: true,
    context: twilioContext,
    identifier: true,
  },
  {
    label: 'Anthropic API key',
    marker: 'sk-ant-',
    body: 'sk-ant-(api|admin)[0-9]{2}-[A-Za-z0-9_-]{80,128}',
  },
];

const providerCredentialMarker = new RegExp(formats.map(({ marker }) => marker).join('|'));
const leadingMarker = new RegExp(`^(?:${providerCredentialMarker.source})`);
// Words that mark a value as a template (`xoxb-TODO-REPLACE-WITH-BOT-TOKEN`) rather than a token.
// The short words (`todo`, `xxx`) must stand alone, or `xxx` must be a long filler run, because a random
// token body contains them by chance; the long words never occur by chance.
const templateWords = /placeholder|replace|insert|(?<![A-Za-z0-9])(?:todo|xxx)(?![A-Za-z0-9])|x{6}/i;
const repeatedProviderBody = /^([A-Za-z0-9_-]{2,16})\1{2,}={0,2}$/;

const placeholderFiller = /example|sample|dummy|fake|your|changeme|redacted/i;
const sampleFiller = /xxxx|0000|1234567|abcdef/i;

// An obvious placeholder of any format: a filler or template word, or a repeated run.
function isPlaceholderToken(token: string) {
  return (
    placeholderFiller.test(token) ||
    /([A-Za-z0-9])\1{9}/.test(token) ||
    templateWords.test(token) ||
    repeatedProviderBody.test(token.replace(leadingMarker, ''))
  );
}

// Sample tokens in docs and tests of a strict format: more filler, a long run of any character, or a
// digit-free body that reads like words. A random body lacks a digit often enough (a few percent for
// several formats) that a missing digit alone does not make a sample.
function looksLikeSampleToken(token: string) {
  if (sampleFiller.test(token) || /(.)\1{9}/.test(token)) return true;
  return !/\d/.test(token) && readsLikeWords(token);
}

// Random letters are about 19% vowels; English words are about twice that. Lower-case words joined by
// separators (`test-slack-token`) can fall short of that share, but a random mixed-case body of these
// lengths is almost never all lower case.
const wordLikeVowelShare = 0.35;
const lowerCaseWords = /^[a-z_-]+$/;
const titleCaseWords = /^[A-Z][a-z]+(?:[-_][A-Z][a-z]+)+$/;
function readsLikeWords(token: string) {
  const letters = token.replace(leadingMarker, '');
  if (lowerCaseWords.test(letters) || titleCaseWords.test(letters)) return true;
  const vowelCount = letters.replaceAll(/[^AEIOUaeiou]/g, '').length;
  return vowelCount / letters.length >= wordLikeVowelShare;
}

const providerCredentialFormats = formats.map(
  ({ label, marker, body, boundary = tokenBoundary, strictSample, context, identifier }) => ({
    label,
    body,
    // Only secret material is confirmed by its format alone.
    confirmable: identifier !== true,
    pattern: new RegExp(`(?<!${boundary})${body}(?!${boundary})`, 'g'),
    exactPattern: new RegExp(`^(?:${body})$`),
    markerPattern: new RegExp(`^(?:${marker})`),
    isPlaceholder: (match: string) =>
      isPlaceholderToken(match) || (strictSample === true && looksLikeSampleToken(match)),
    // `nearby` is called only for a format that needs context, so callers can build it lazily.
    hasContext: (nearby: () => string) => context === undefined || context.test(nearby()),
  }),
);

/** The lines within the context radius of `lines[index]`, which a context-dependent format searches. */
function linesAround(lines: readonly string[], index: number): string {
  return lines.slice(Math.max(0, index - contextLineRadius), index + contextLineRadius + 1).join('\n');
}

/** The source lines within the context radius of line `line`, cut from `text` at its cached line starts. */
function textLinesAround(text: string, lineStarts: readonly number[], line: number): string {
  const start = lineStarts[Math.max(0, line - contextLineRadius)] ?? 0;
  return text.slice(start, lineStarts[line + contextLineRadius + 1] ?? text.length);
}

// `nearby` gives the text around the token at `index` in `text` for formats that need context; by default only
// `text` itself.
// With `secretsOnly`, identifier formats that are never confirmed do not count.
function hasProviderCredential(
  text: string,
  nearby: (token: string, index: number) => string = () => text,
  secretsOnly = false,
): boolean {
  return (
    providerCredentialMarker.test(text) &&
    providerCredentialFormats.some(({ pattern, isPlaceholder, hasContext, confirmable }) => {
      if (secretsOnly && !confirmable) return false;
      for (const match of text.matchAll(pattern)) {
        if (!isPlaceholder(match[0]) && hasContext(() => nearby(match[0], match.index))) return true;
      }
      return false;
    })
  );
}

// The public type marker (for example "AKIA" or "ghp_") of a value that is, as a whole, a token of a
// known provider format. Any other value has no part that is safe to show.
function providerTypeMarker(value: string): string | undefined {
  for (const { exactPattern, markerPattern } of providerCredentialFormats) {
    if (exactPattern.test(value)) return markerPattern.exec(value)?.[0];
  }
  return undefined;
}

export {
  providerCredentialFormats,
  providerCredentialMarker,
  hasProviderCredential,
  linesAround,
  textLinesAround,
  providerTypeMarker,
  googleApiKeyLabel,
};
