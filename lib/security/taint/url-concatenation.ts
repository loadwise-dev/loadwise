// Where a value appended to fixed URL text can land, shared by the redirect and request-forgery
// rules. Modelled on CodeQL's UrlConcatenation.qll: text before the appended value that already
// reaches a path, query or fragment keeps the value from choosing the host.

/** The part of a URL a value appended after some fixed text can still choose. */
export type AppendedUrlPart = 'path' | 'host' | 'whole';

// A scheme and a complete host followed by a path, query or fragment: the rest cannot change the
// host.
const fixedOrigin = /^[a-z][a-z\d+.-]*:\/\/[^/?#\\]+[/?#]/i;
// A relative reference whose first path segment is literal: `./callback?`, `original/`,
// `../login#`. With no colon before the first separator it is not a scheme, so it resolves against
// the current URL and the rest cannot choose a host. Leading whitespace is stripped by the URL
// parser, so it could hide a `//`.
const relativeReference = /^[^:/\\?#\s][^:/\\?#]*[/?#]/;
// Everything after the first `?` or `#` is query or fragment, whatever came before it.
const queryOrFragment = /[?#]/;
// A scheme, possibly with a partial host: the rest still chooses the host.
const openHost = /^[a-z][a-z\d+.-]*:\/\/[^/?#]*$/i;
// Character codes below the space: URL parsing strips them at the start and removes tabs and line
// breaks anywhere, so `\x01//evil.example` and `/\t/evil.example` still name a host.
const firstPrintableCharCode = 0x20;

/** `https://host/`, `https://host?`: a scheme and a complete host, so the host is fixed. */
export function startsWithFixedOrigin(text: string): boolean {
  return fixedOrigin.test(text);
}

/** `/path`: a path on the current origin, not `//host` or `/\host`, which browsers read alike. */
export function beginsLocalPath(text: string): boolean {
  return text.startsWith('/') && text.charCodeAt(1) >= firstPrintableCharCode && text[1] !== '/' && text[1] !== '\\';
}

/**
 * Whether literal text at the start of a URL already fixes its host, so anything appended to it can
 * change at most the path, query or fragment.
 */
export function fixesUrlHost(text: string): boolean {
  if (startsWithStrippedCharacter(text)) return false;
  return fixedOrigin.test(text) || beginsLocalPath(text) || relativeReference.test(text) || queryOrFragment.test(text);
}

// A leading control character or space is stripped before parsing, so the text after it decides.
function startsWithStrippedCharacter(text: string): boolean {
  return text.length > 0 && text.charCodeAt(0) <= firstPrintableCharCode;
}

/**
 * The part of a URL a value appended after `prefix` can choose. `textAfterBase` is the literal text
 * since the last clean runtime piece (env, config, `req.protocol`), or undefined when every piece so
 * far is literal.
 */
export function appendedUrlPart(prefix: string, textAfterBase?: string): AppendedUrlPart {
  if (fixesUrlHost(prefix)) return 'path';
  if (textAfterBase !== undefined && fixesHostAfterBase(textAfterBase)) return 'path';
  if (openHost.test(prefix)) return 'host';
  return 'whole';
}

// After a base whose value is unknown, a slash starts its path and a `?` or `#` its query or
// fragment: `${origin}/files/`, `${base}?next=`.
function fixesHostAfterBase(text: string): boolean {
  return text === '/' || beginsLocalPath(text) || queryOrFragment.test(text);
}
