// Web server configuration checks for Nginx (nginx.conf, *.conf under nginx/ or conf.d/) and Apache
// (httpd.conf, apache2.conf, .htaccess). Directive names of the two servers do not overlap, so
// every candidate file is read with both grammars.
import { checkConfiguredHeaders } from './http-headers.js';
import type { ConfiguredHeader } from './http-headers.js';
import type { FileFinding } from '../types/file-finding.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const directoryListingRule = 'web-server-directory-listing';
const versionRule = 'web-server-version-exposed';
const legacyTlsRule = 'web-server-legacy-tls';
const proxyHostRule = 'nginx-proxy-pass-request-host';

const configName = /(?:^|\/)(?:(?:nginx|httpd|apache2?)(?:\.[\w-]+)*\.conf(?:\.template)?|\.htaccess)$/i;
const configFolderFile =
  /(?:^|\/)(?:nginx|conf\.d|sites-(?:available|enabled)|apache2?|httpd)\/(?:[^/]+\/)*[^/]+\.conf(?:\.template)?$/i;
const legacyProtocols = new Set(['sslv2', 'sslv3', 'tlsv1', 'tlsv1.1']);
// Nginx variables that hold request text: headers, query arguments, cookies, and the Host value
// ($hostname, the machine's own name, is not one of them).
const requestVariable = /\$\{?(host|http_\w+|arg_\w+|cookie_\w+)(?!\w)\}?/i;
const proxyTarget = /^(?:(?:[a-z]+|\$\{?scheme\}?):\/\/)?/i;
const regexCapture = /^\$\{?([1-9])\}?(?=$|[/:$?])/;
const literalServerName = /^[a-z0-9-]+(?:\.[a-z0-9-]+)+$/i;
const exposingServerTokens = new Set(['full', 'os', 'min', 'minor', 'minimal']);
// Real configurations nest a few levels; deeper braces are not tracked as blocks.
const maxBlockDepth = 64;
// Nginx separates words with ASCII whitespace only; the line break is handled on its own.
const asciiSpace = new Set([' ', '\t', '\r', '\f', '\v']);
const apacheDirectives = new Set(['options', 'servertokens', 'sslprotocol', 'header']);
const apacheHeaderActions = new Set(['set', 'add', 'append', 'merge']);
const originVariable = /^\$\{?http_origin\}?$/i;
// Origin regex checks: an alternative starting at the scheme cannot match inside another origin,
// and a `.*` or `.+` not followed by `\.` lets any text complete the host (`evilexample.com`,
// or every origin for `^https://.*$`). A leading inline option such as `(?i)` is skipped.
const inlineOptions = /^\(\?[a-z]+\)/i;
const startsWithScheme = /^\(?https?/i;
const endAnchor = /(?<!\\)\$$/;
const hostWildcard = /(?<!\\)(?:\.|\[\^\/\])[*+](?!\\\.)/;
// A wildcard followed by just one label (such as .com) has no fixed domain owner.
const wildcardWithOnlyTld = /(?<!\\)(?:\.|\[\^\/\])[*+]\\\.[a-z0-9-]+(?=\$|:|\(:)/i;
// Map entries that configure the map instead of matching a value.
const mapParameters = new Set(['hostnames', 'volatile', 'include']);

function isWebServerConfig(file: string): boolean {
  const normalized = normalizeSlashes(file);
  return configName.test(normalized) || configFolderFile.test(normalized);
}

interface Directive {
  name: string;
  args: string[];
  line: number;
  column: number;
  parent?: Directive;
  children: Directive[];
  // Nearest enclosing blocks, copied from the parent when the directive is created so no check
  // walks up a deeply nested file.
  server?: Directive;
  location?: Directive;
}

function childOf(block: Directive, name: string, args: string[], line: number, column: number): Directive {
  return {
    name,
    args,
    line,
    column,
    parent: block,
    children: [],
    server: block.name === 'server' ? block : block.server,
    location: block.name === 'location' ? block : block.location,
  };
}

// Reads Nginx words, directives and blocks in one pass; quotes, `#` comments and `${var}` are
// honoured, and an unbalanced `}` is ignored.
class NginxReader {
  readonly root: Directive = { name: '', args: [], line: 0, column: 0, children: [] };
  private block = this.root;
  private depth = 0;
  // Braces past maxBlockDepth, read as plain statement ends so they cost no block objects.
  private flattenedBlocks = 0;
  private words: string[] = [];
  private start: { line: number; column: number } | undefined;
  private word = '';
  private inWord = false;
  private line = 1;
  private lineStart = 0;
  private readonly text: string;

  constructor(text: string) {
    this.text = text;
  }

  read(): Directive {
    for (let index = 0; index < this.text.length; index++) index = this.readAt(index);
    return this.root;
  }

  // Handles the character at index and returns the index of the last character it consumed.
  private readAt(index: number): number {
    const char = this.text[index];
    if (char === '\n') {
      this.endWord();
      this.newLine(index);
    } else if (char === '"' || char === "'") return this.readQuoted(index, char);
    else if (char === '#' && !this.inWord) return this.lineEnd(index);
    else if (char === ';') this.endStatement(false);
    else if (char === '{' && !(this.inWord && this.word.endsWith('$'))) this.endStatement(true);
    else if (char === '}') this.closeBlock();
    else if (asciiSpace.has(char)) this.endWord();
    else return this.readWordCharacter(index, char);
    return index;
  }

  private newLine(index: number) {
    this.line++;
    this.lineStart = index + 1;
  }

  private lineEnd(index: number): number {
    const end = this.text.indexOf('\n', index);
    return end === -1 ? this.text.length - 1 : end - 1;
  }

  private readQuoted(index: number, quote: string): number {
    this.beginWord(index);
    let cursor = index + 1;
    for (; cursor < this.text.length && this.text[cursor] !== quote; cursor++) {
      // Nginx drops the backslash only before a quote or a backslash; regexes keep `\.` as written.
      if (this.text[cursor] === '\\' && (this.text[cursor + 1] === quote || this.text[cursor + 1] === '\\')) cursor++;
      if (this.text[cursor] === '\n') this.newLine(cursor);
      this.word += this.text[cursor];
    }
    return cursor;
  }

  private readWordCharacter(index: number, char: string): number {
    this.beginWord(index);
    this.word += char;
    if (char !== '{') return index;
    // `${name}` stays one word.
    let cursor = index + 1;
    while (cursor < this.text.length && this.text[cursor] !== '}' && this.text[cursor] !== '\n') cursor++;
    this.word += this.text.slice(index + 1, cursor);
    if (this.text[cursor] === '}') this.word += '}';
    return cursor;
  }

  private endWord() {
    if (this.inWord) this.words.push(this.word);
    this.word = '';
    this.inWord = false;
  }

  private beginWord(index: number) {
    if (!this.words.length && !this.inWord) this.start = { line: this.line, column: index - this.lineStart + 1 };
    this.inWord = true;
  }

  private endStatement(requestsBlock: boolean) {
    this.endWord();
    const opensBlock = requestsBlock && this.depth < maxBlockDepth;
    if (requestsBlock && !opensBlock) this.flattenedBlocks++;
    if (opensBlock) this.depth++;
    const [name, ...args] = this.words;
    if (name !== undefined && this.start) {
      const directive = childOf(this.block, name, args, this.start.line, this.start.column);
      this.block.children.push(directive);
      if (opensBlock) this.block = directive;
    } else if (opensBlock) {
      const anonymous = childOf(this.block, '', [], this.line, 1);
      this.block.children.push(anonymous);
      this.block = anonymous;
    }
    this.words = [];
    this.start = undefined;
  }

  private closeBlock() {
    this.endStatement(false);
    if (this.flattenedBlocks) {
      this.flattenedBlocks--;
      return;
    }
    if (this.block === this.root) return;
    this.depth--;
    this.block = this.block.parent ?? this.root;
  }
}

function parseNginx(text: string): Directive {
  return new NginxReader(text).read();
}

function directivesOf(root: Directive): Directive[] {
  const all: Directive[] = [];
  const pending = [...root.children].reverse();
  for (let directive = pending.pop(); directive; directive = pending.pop()) {
    all.push(directive);
    for (let index = directive.children.length - 1; index >= 0; index--) pending.push(directive.children[index]);
  }
  return all;
}

// Only a server block that can receive arbitrary Host values (the default server, or one with a
// wildcard, regex or catch-all name) lets the client choose $host.
function hostReason(directive: Directive): string | undefined {
  const { server } = directive;
  if (!server) return undefined;
  const names = server.children.filter(({ name }) => name === 'server_name').flatMap(({ args }) => args);
  const isDefault = server.children.some(
    ({ name, args }) => name === 'listen' && args.some((arg) => arg === 'default_server' || arg === 'default'),
  );
  if (isDefault || !names.length || !names.every((name) => literalServerName.test(name))) return undefined;
  return 'The server block matches only its listed server_name values unless it is the default server for its port.';
}

// A numbered capture of a regex location holds part of the request path, which the client chooses.
function pathCapture(directive: Directive, host: string): string | undefined {
  const capture = regexCapture.exec(host)?.[1];
  const { location } = directive;
  return capture && /^~\*?$/.test(location?.args[0] ?? '') ? capture : undefined;
}

function checkProxyPass(directive: Directive): FileFinding | undefined {
  const target = directive.args[0] ?? '';
  const host = target.slice(proxyTarget.exec(target)?.[0].length ?? 0).split(/[/:?#]/, 1)[0];
  const variable = requestVariable.exec(host)?.[1] ?? pathCapture(directive, host);
  if (!variable) return undefined;
  const fromHost = /^(?:host|http_host)$/i.test(variable);
  const contextualReason = fromHost ? hostReason(directive) : undefined;
  return {
    ruleId: proxyHostRule,
    line: directive.line,
    column: directive.column,
    ...(contextualReason && { contextualReason }),
    message: `proxy_pass uses the client-controlled value $${variable} in its upstream host. The client may be able to redirect requests to unintended services. Proxy to a fixed upstream or a map of allowed hosts.`,
  };
}

function variableName(word: string): string | undefined {
  return /^\$\{?(\w+)\}?$/.exec(word)?.[1].toLowerCase();
}

// The words of an `if` condition without the parentheses the reader keeps on the first and last.
function conditionWords(args: readonly string[]): string[] {
  const words = args.map((arg, index) => {
    const opened = index === 0 ? arg.replace(/^\(/, '') : arg;
    return index === args.length - 1 ? opened.replace(/\)$/, '') : opened;
  });
  return words.filter(Boolean);
}

// The top-level alternatives of a regex, after removing one group around the whole pattern.
function regexBranches(regex: string, unwrap = true): string[] {
  const branches: string[] = [];
  let depth = 0;
  let inClass = false;
  let start = 0;
  let outerGroupEnd = -1;
  for (let index = 0; index < regex.length; index++) {
    const char = regex[index];
    if (char === '\\') index++;
    else if (inClass) inClass = char !== ']';
    else if (char === '[') inClass = true;
    else if (char === '(') depth++;
    else if (char === ')' && --depth === 0 && regex[0] === '(' && outerGroupEnd < 0) outerGroupEnd = index;
    else if (char === '|' && depth === 0) {
      branches.push(regex.slice(start, index));
      start = index + 1;
    }
  }
  if (unwrap && !branches.length && outerGroupEnd === regex.length - 1) return regexBranches(regex.slice(1, -1), false);
  branches.push(regex.slice(start));
  return branches;
}

// True when every alternative ends with `$` and starts with `^` or a scheme, with no `.*` running
// into a host name, so `evil-example.com` and `example.com.evil.net` cannot match.
function isAnchoredOriginRegex(regex: string): boolean {
  return regexBranches(regex.replace(inlineOptions, '')).every(
    (branch) =>
      (branch.startsWith('^') || startsWithScheme.test(branch)) &&
      endAnchor.test(branch) &&
      !hostWildcard.test(branch) &&
      !wildcardWithOnlyTld.test(branch),
  );
}

// True for a test that passes only listed origins: $http_origin compared (or, negated, rejected)
// with `=` or an anchored regex.
function testsListedOrigins(words: readonly string[], negated: boolean): boolean {
  const [subject = '', operator = '', pattern = ''] = words;
  if (!originVariable.test(subject) || !pattern || operator.startsWith('!') !== negated) return false;
  const comparison = operator.replace(/^!/, '');
  return comparison === '=' || (/^~\*?$/.test(comparison) && isAnchoredOriginRegex(pattern));
}

// Variables that reflect the request origin and variables that only a listed origin makes true.
interface OriginVariables {
  reflecting: Set<string>;
  trusted: Set<string>;
}

// A map from $http_origin reflects any origin when a default or unanchored entry copies
// $http_origin, and is a trusted check when every such entry yields an empty value or 0.
function classifyOriginMap(map: Directive, variables: OriginVariables) {
  const target = variableName(map.args[1] ?? '');
  if (!target) return;
  const unlisted = map.children.filter(({ name }) => {
    if (mapParameters.has(name)) return false;
    const regex = /^~\*?(.*)$/s.exec(name)?.[1];
    return name === 'default' || (regex !== undefined && !isAnchoredOriginRegex(regex));
  });
  const values = unlisted.flatMap(({ args }) => args);
  if (values.some((value) => originVariable.test(value))) variables.reflecting.add(target);
  else if (values.every((value) => value === '' || value === '0')) variables.trusted.add(target);
}

// True when a value the flag gets for any origin passes the `if` test: `= value` matches it, and a
// plain test passes anything but empty and 0. Other comparisons are not modelled.
function passesElsewhere([flag = '', operator, pattern]: readonly string[], elsewhere: FlagValues): boolean {
  const name = variableName(flag) ?? '';
  if (operator === '=') return elsewhere.values.get(name)?.has(pattern ?? '') ?? false;
  return operator === undefined && elsewhere.truthy.has(name);
}

// Values flags are set to outside listed-origin blocks, and the flags given a true value there.
interface FlagValues {
  values: Map<string, Set<string>>;
  truthy: Set<string>;
}

// Blocks where only listed origins arrive: inside an `if` that matches them, or one that tests a
// trusted variable, and blocks holding an `if` that returns for every other origin. A variable
// set inside such a block becomes trusted. A value it is also set to elsewhere reaches every origin,
// so a test that this value (or, for a plain test, any value but empty and 0) passes is not
// trusted. A `set` in an outer block runs before a nested `if` wherever it is written, so the
// values a first pass finds are applied again in a second one.
function listedOriginBlocks(directives: readonly Directive[], variables: OriginVariables): Set<Directive | undefined> {
  const guarded = new Set<Directive | undefined>();
  for (const directive of directives) {
    const words = directive.name === 'if' ? conditionWords(directive.args) : [];
    const returns = directive.children.some(({ name }) => name === 'return');
    if (returns && testsListedOrigins(words, true)) guarded.add(directive.parent);
  }
  const first = flagPass(directives, variables, guarded, { values: new Map(), truthy: new Set() });
  return flagPass(directives, variables, guarded, first.elsewhere).blocks;
}

// One pass in document order, which reaches each block before its children.
function flagPass(
  directives: readonly Directive[],
  variables: OriginVariables,
  guarded: ReadonlySet<Directive | undefined>,
  known: FlagValues,
): { blocks: Set<Directive | undefined>; elsewhere: FlagValues } {
  const blocks = new Set(guarded);
  const elsewhere: FlagValues = { values: new Map(), truthy: new Set() };
  for (const directive of directives) {
    const inListed = blocks.has(directive.parent);
    const words = directive.name === 'if' ? conditionWords(directive.args) : [];
    const tested = variableName(words[0] ?? '') ?? '';
    const testsTrusted =
      variables.trusted.has(tested) && !passesElsewhere(words, known) && !passesElsewhere(words, elsewhere);
    if (inListed || testsListedOrigins(words, false) || testsTrusted) blocks.add(directive);
    const flag = directive.name === 'set' ? variableName(directive.args[0] ?? '') : undefined;
    const value = directive.args[1] ?? '';
    if (flag && inListed) variables.trusted.add(flag);
    else if (flag) {
      elsewhere.values.set(flag, (elsewhere.values.get(flag) ?? new Set()).add(value));
      if (value !== '' && value !== '0') elsewhere.truthy.add(flag);
    }
  }
  return { blocks, elsewhere };
}

function nginxHeaderFindings(directives: readonly Directive[]): FileFinding[] {
  const variables: OriginVariables = { reflecting: new Set(), trusted: new Set() };
  for (const directive of directives)
    if (directive.name === 'map' && originVariable.test(directive.args[0] ?? ''))
      classifyOriginMap(directive, variables);
  const listedOrigins = listedOriginBlocks(directives, variables);
  const byBlock = new Map<Directive | undefined, ConfiguredHeader[]>();
  for (const directive of directives) {
    if (directive.name !== 'add_header' || directive.args.length < 2) continue;
    const headers = byBlock.get(directive.parent) ?? [];
    headers.push({ name: directive.args[0], value: directive.args[1], line: directive.line, column: directive.column });
    byBlock.set(directive.parent, headers);
  }
  const reflects = (value: string) => originVariable.test(value) || variables.reflecting.has(variableName(value) ?? '');
  return [...byBlock].flatMap(([block, headers]) =>
    checkConfiguredHeaders(headers, (value) => !listedOrigins.has(block) && reflects(value)),
  );
}

function checkNginx(text: string): FileFinding[] {
  const directives = directivesOf(parseNginx(text));
  const findings: FileFinding[] = [];
  for (const directive of directives) {
    const { name, args, line, column } = directive;
    const value = args[0]?.toLowerCase();
    if (name === 'autoindex' && value === 'on') {
      findings.push({
        ruleId: directoryListingRule,
        line,
        column,
        message:
          'autoindex on lists every file in the served folder, including backups and files nobody linked to. Turn it off unless the folder is meant to be browsed.',
      });
    } else if (name === 'server_tokens' && value === 'on') {
      findings.push({
        ruleId: versionRule,
        line,
        column,
        message:
          'server_tokens on adds the Nginx version to the Server header and error pages, which helps match the server to known vulnerabilities. Use server_tokens off.',
      });
    } else if (name === 'ssl_protocols') {
      const legacy = args.filter((protocol) => legacyProtocols.has(protocol.toLowerCase()));
      if (legacy.length) findings.push(legacyTlsFinding(legacy, line, column));
    } else if (name === 'proxy_pass') {
      const finding = checkProxyPass(directive);
      if (finding) findings.push(finding);
    }
  }
  findings.push(...nginxHeaderFindings(directives));
  return findings;
}

function legacyTlsFinding(protocols: readonly string[], line: number, column: number): FileFinding {
  return {
    ruleId: legacyTlsRule,
    line,
    column,
    message: `The TLS configuration enables ${protocols.join(', ')}, which are deprecated (RFC 8996) and open to downgrade attacks. Allow only TLSv1.2 and TLSv1.3.`,
  };
}

// Apache's `all` always includes TLSv1 and TLSv1.1 (SSLv3 depends on the OpenSSL build), so those
// two count unless a later `-TLSv1` or `-TLSv1.1` removes them.
function apacheLegacyProtocols(args: readonly string[]): string[] {
  const enabled = new Map<string, string>();
  for (const arg of args) {
    const protocol = arg.replace(/^[+-]/, '').toLowerCase();
    if (arg.startsWith('-')) {
      if (protocol === 'all') enabled.clear();
      else enabled.delete(protocol);
    } else if (protocol === 'all') {
      enabled.set('tlsv1', 'TLSv1').set('tlsv1.1', 'TLSv1.1');
    } else if (legacyProtocols.has(protocol)) {
      enabled.set(protocol, arg.replace(/^\+/, ''));
    }
  }
  return [...enabled.values()];
}

// Splits one Apache directive line into words, keeping quoted text together.
function apacheWords(line: string): string[] {
  const words: string[] = [];
  const word = /"((?:[^"\\]|\\.)*)"|'([^']*)'|(\S+)/g;
  for (const match of line.matchAll(word)) words.push(match[1] ?? match[2] ?? match[3]);
  return words;
}

function checkApacheDirective(
  words: readonly string[],
  line: number,
  column: number,
  headers: ConfiguredHeader[],
): FileFinding | undefined {
  const [name = '', ...args] = words;
  const directive = name.toLowerCase();
  if (
    directive === 'options' &&
    args.some((arg) => /^\+?(?:indexes|all)$/i.test(arg)) &&
    !args.some((arg) => /^-indexes$/i.test(arg))
  ) {
    return {
      ruleId: directoryListingRule,
      line,
      column,
      message:
        'Options enables Indexes, so Apache lists every file in a folder without an index page. Use Options -Indexes unless the folder is meant to be browsed.',
    };
  }
  if (directive === 'servertokens' && exposingServerTokens.has(args[0]?.toLowerCase() ?? '')) {
    return {
      ruleId: versionRule,
      line,
      column,
      message: `ServerTokens ${args[0]} adds the Apache version to the Server header, which helps match the server to known vulnerabilities. Use ServerTokens Prod.`,
    };
  }
  if (directive === 'sslprotocol') {
    const legacy = apacheLegacyProtocols(args);
    return legacy.length ? legacyTlsFinding(legacy, line, column) : undefined;
  }
  if (directive === 'header') {
    const rest = /^(?:always|onsuccess)$/i.test(args[0] ?? '') ? args.slice(1) : args;
    if (apacheHeaderActions.has(rest[0]?.toLowerCase() ?? '') && rest.length >= 3)
      headers.push({ name: rest[1], value: rest[2], line, column });
  }
  return undefined;
}

function checkApache(text: string): FileFinding[] {
  const findings: FileFinding[] = [];
  const sections: ConfiguredHeader[][] = [[]];
  const finished: ConfiguredHeader[][] = [];
  const lines = text.split(/\r?\n/);
  for (let index = 0; index < lines.length; index++) {
    const line = lines[index];
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const column = line.length - line.trimStart().length + 1;
    if (trimmed.startsWith('</')) {
      if (sections.length > 1) finished.push(sections.pop() ?? []);
      continue;
    }
    if (trimmed.startsWith('<')) {
      sections.push([]);
      continue;
    }
    // Only the directives this check reads are split into words.
    if (!apacheDirectives.has(/^\S+/.exec(trimmed)?.[0].toLowerCase() ?? '')) continue;
    const finding = checkApacheDirective(apacheWords(trimmed), index + 1, column, sections[sections.length - 1]);
    if (finding) findings.push(finding);
  }
  for (const headers of [...finished, ...sections]) findings.push(...checkConfiguredHeaders(headers));
  return findings;
}

function checkWebServerConfig(text: string): FileFinding[] {
  return [...checkNginx(text), ...checkApache(text)].sort((first, second) => first.line - second.line);
}

export { checkWebServerConfig, isWebServerConfig };
