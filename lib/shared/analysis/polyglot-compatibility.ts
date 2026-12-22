import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createInterface } from 'node:readline';
import type { Readable } from 'node:stream';
import type { AstGrepMatch } from '../../performance/types/ast-grep-match.js';
import { readBoundedSourceBytes } from '../system/component-source.js';

const spaceByte = 0x20;
const maxAssignmentLookaheadBytes = 64;
const csharpCandidateId = 'csharp-conditional-access-in-error';
const csharpCandidate = {
  id: csharpCandidateId,
  language: 'CSharp',
  severity: 'hint',
  message: 'Candidate for conditional assignment compatibility.',
  rule: { kind: 'conditional_access_expression', inside: { kind: 'ERROR', stopBy: 'end' } },
};
// Newer C# grammars recover `target?.Value = ;` as an assignment whose right side is a missing node, not an ERROR.
const csharpMissingRightSide = { kind: 'assignment_expression', not: { has: { field: 'right', regex: '\\S' } } };
const csharpMissingAssignmentValue = {
  id: 'polyglot-parse-error-csharp-missing-rhs',
  language: 'CSharp',
  severity: 'warning',
  message: 'The assignment is missing its right-hand expression.',
  rule: csharpMissingRightSide,
};
const javaAnnotatedVarargs =
  /^([\w$.]+(?:<[^()<>{};]+>)?(?:\[\])?\s+)@([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)(?=\s+\.\.\.\s+[A-Za-z_$][\w$]*$)/;
const javaReservedWords = new Set(
  (
    'abstract assert boolean break byte case catch char class const continue default do double else enum extends final ' +
    'finally float for goto if implements import instanceof int interface long native new package private protected ' +
    'public return short static strictfp super switch synchronized this throw throws transient try void volatile while ' +
    'true false null _'
  ).split(' '),
);
const csharpConditionalMember = /^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*\?\.[A-Za-z_]\w*$/;

// Grammar gaps the bundled parsers do not cover yet. Each candidate marks the token that a same-length rewrite
// replaces, so the retried tree has the shape the newer language version gives the original code.
const goNewCandidateId = 'go-new-call-candidate';
const kotlinAnnotatedFunctionTypeId = 'kotlin-annotated-function-type-candidate';
const cTypeofCandidateId = 'c-typeof-address-candidate';
const candidateMessage = 'Candidate for grammar compatibility.';
const grammarGapCandidates: Record<string, object> = {
  // Go 1.26 accepts an expression in `new(expr)`; tree-sitter-go only accepts a type there.
  Go: { id: goNewCandidateId, rule: { kind: 'identifier', regex: '^new$' } },
  // A space before the parentheses makes them a function type, not the annotation's arguments.
  Kotlin: {
    id: kotlinAnnotatedFunctionTypeId,
    rule: { kind: 'annotation', regex: String.raw`^@[A-Za-z_][\w.]*\s+\(` },
  },
  // GNU `__typeof__(&name)`; tree-sitter-c reads typeof as a macro that takes a type.
  C: { id: cTypeofCandidateId, rule: { kind: 'identifier', regex: '^(?:__typeof__|__typeof|typeof)$' } },
};
const candidateIds = new Set([csharpCandidateId, goNewCandidateId, kotlinAnnotatedFunctionTypeId, cTypeofCandidateId]);
// A type-only argument (`new([]byte)`, `new(map[K]V)`) parses only in the built-in form.
const goNewExpressionArgument = /^\s*\(\s*(?!\[|<-|(?:map|chan|func|struct|interface)\b)/;
const kotlinAnnotationName = /^@[A-Za-z_][\w.]*/;
const cTypeofAddress = /^(\s*\(\s*)&\s*[A-Za-z_]\w*\s*\)/;
const maxRewriteLookaheadBytes = 256;
const maxRetryRounds = 4;

// Go 1.27 permits type parameters on methods. Only mask a single plain
// [Name Constraint] when the parser rejected one of those two identifiers.
const goGenericMethod =
  /^func[ \t]+\([A-Za-z_]\w*[ \t]+\*?[A-Za-z_]\w*\)[ \t]+[A-Za-z_]\w*(\[([A-Za-z_]\w*)[ \t]+([A-Za-z_]\w*)\])(?=[ \t]*\()/;
const goReserved = new Set(
  'break default func interface select case defer go map struct chan else goto package switch const fallthrough if range type continue for import return var'.split(
    ' ',
  ),
);

function maskGoMethodParameter(match: AstGrepMatch, original: Buffer, input: Buffer): boolean {
  const { start } = match.range.byteOffset;
  const line = start - match.range.start.column;
  if (line < 0 || start - line >= maxRewriteLookaheadBytes) return false;
  const signature = goGenericMethod.exec(original.toString('latin1', line, line + maxRewriteLookaheadBytes));
  if (!signature) return false;
  const [prefix, parameters, name, constraint] = signature;
  if (goReserved.has(name) || goReserved.has(constraint)) return false;
  const end = line + prefix.length;
  const begin = end - parameters.length;
  if (
    !(start === begin + 1 && match.text === name) &&
    !(start === end - 1 - constraint.length && match.text === constraint)
  )
    return false;
  input.fill(spaceByte, begin, end);
  return true;
}

function grammarGapCandidate(parser: string): object | undefined {
  const candidate = grammarGapCandidates[parser];
  return candidate && { ...candidate, language: parser, severity: 'hint', message: candidateMessage };
}

function syntaxError(match: AstGrepMatch): boolean {
  return match.ruleId === 'syntax-error' || match.ruleId.startsWith('polyglot-parse-error-');
}

function compatibilityMatch(match: AstGrepMatch): boolean {
  return syntaxError(match) || candidateIds.has(match.ruleId);
}

/** Rewrites one grammar-gap candidate in place, keeping every byte offset. Returns whether it changed the input. */
function rewriteGrammarGap(match: AstGrepMatch, original: Buffer, input: Buffer): boolean {
  const { start, end } = match.range.byteOffset;
  const following = original.toString('latin1', end, end + maxRewriteLookaheadBytes);
  if (match.ruleId === goNewCandidateId) {
    if (!goNewExpressionArgument.test(following)) return false;
    // `ne_` is an ordinary function name, so the call takes any expression.
    input[end - 1] = '_'.charCodeAt(0);
    return true;
  }
  if (match.ruleId === kotlinAnnotatedFunctionTypeId) {
    const name = kotlinAnnotationName.exec(match.text);
    if (!name) return false;
    input.fill(spaceByte, start, start + name[0].length);
    return true;
  }
  if (match.ruleId === cTypeofCandidateId) {
    const address = cTypeofAddress.exec(following);
    if (!address) return false;
    input[end + address[1].length] = spaceByte;
    return true;
  }
  return false;
}

// Some launchers print warnings on stdout. Ignore those, but never silently discard a
// truncated match and report a clean scan.
export function parseAstGrepMatch(line: string): AstGrepMatch | undefined {
  if (!line.trimStart().startsWith('{')) return;
  let match: AstGrepMatch;
  try {
    match = JSON.parse(line);
  } catch {
    throw new Error('ast-grep returned malformed match JSON.');
  }
  if (typeof match.file !== 'string' || typeof match.ruleId !== 'string' || !match.range?.start) {
    throw new Error('ast-grep returned an incomplete match.');
  }
  return match;
}

async function readMatches(stream: Readable, matches: AstGrepMatch[]): Promise<void> {
  for await (const line of createInterface({ input: stream, crlfDelay: Infinity })) {
    const match = parseAstGrepMatch(line);
    if (match) matches.push(match);
  }
}

/** Returns `source` with every rewrite the evidence supports, or undefined when none applies or the evidence is stale. */
function applyRewrites(language: string, evidence: readonly AstGrepMatch[], source: Buffer): Buffer | undefined {
  const input = Buffer.from(source);
  let changed = false;
  for (const match of evidence) {
    const { start, end } = match.range.byteOffset;
    if (source.toString('utf8', start, end) !== match.text) return;
    if (rewriteGrammarGap(match, source, input)) changed = true;
    if (language === 'Go' && syntaxError(match) && maskGoMethodParameter(match, source, input)) changed = true;
    if (language === 'Java' && syntaxError(match)) {
      const annotation = javaAnnotatedVarargs.exec(match.text);
      if (!annotation || annotation[2].split('.').some((name) => javaReservedWords.has(name))) continue;
      const offset = start + Buffer.byteLength(annotation[1]);
      input.fill(spaceByte, offset, offset + annotation[2].length + 1);
      changed = true;
    }
    if (match.ruleId === csharpCandidateId && csharpConditionalMember.test(match.text)) {
      if (!/^\s*=(?!=|>)/.test(source.toString('latin1', end, end + maxAssignmentLookaheadBytes))) continue;
      input[start + match.text.indexOf('?')] = spaceByte;
      changed = true;
    }
  }
  return changed ? input : undefined;
}

const newlineByte = 0x0a;
const carriageReturnByte = 0x0d;
const phpOpenTag = /^<\?php(?=[\s]|$)/i;
const phpHeredocStart = /^<<<[ \t]*(["']?)([A-Za-z_\x80-\xff][\w\x80-\xff]*)\1\r?\n/;
const phpIdentifierByte = /[\w\x80-\xff]/;

function isAsciiWhitespace(byte: number): boolean {
  return byte === spaceByte || byte === 0x09 || byte === newlineByte || byte === carriageReturnByte || byte === 0x0c;
}

/** The offset after a quoted PHP string that opens at `start`, or the source length when it never closes. */
function phpStringEnd(source: Buffer, start: number): number {
  const quote = source[start];
  for (let index = start + 1; index < source.length; index++) {
    if (source[index] === 0x5c) index++;
    else if (source[index] === quote) return index + 1;
  }
  return source.length;
}

/** The offset after the closing identifier of a heredoc or nowdoc whose body starts at `body`, or the source length. */
function phpHeredocEnd(text: string, body: number, identifier: string): number {
  for (let line = body; line < text.length;) {
    let start = line;
    while (text[start] === ' ' || text[start] === '\t') start++;
    const end = start + identifier.length;
    if (text.startsWith(identifier, start) && !phpIdentifierByte.test(text[end] ?? '')) return end;
    const newline = text.indexOf('\n', line);
    if (newline === -1) break;
    line = newline + 1;
  }
  return text.length;
}

function blankPhpText(input: Buffer, start: number, end: number): void {
  for (let at = start; at < end; at++) {
    if (input[at] !== newlineByte && input[at] !== carriageReturnByte) input[at] = spaceByte;
  }
}

/** The offset of the next `<?php` or `<?=` from `start`, or the source length. */
function phpOpenTagStart(text: string, start: number): number {
  let open = text.indexOf('<?', start);
  while (open !== -1 && text[open + 2] !== '=' && !phpOpenTag.test(text.slice(open, open + 6)))
    open = text.indexOf('<?', open + 2);
  return open === -1 ? text.length : open;
}

function startsPhpLineComment(text: string, index: number): boolean {
  return (text[index] === '/' && text[index + 1] === '/') || (text[index] === '#' && text[index + 1] !== '[');
}

/** The offset of the `?>` that cuts short a line comment at `start`, or else of the end of its line. */
function phpLineCommentEnd(text: string, start: number): number {
  const newline = text.indexOf('\n', start);
  const lineEnd = newline === -1 ? text.length : newline;
  const closeInLine = text.slice(start, lineEnd).indexOf('?>');
  return closeInLine === -1 ? lineEnd : start + closeInLine;
}

/** The offset after the string, block comment, heredoc or single character at `index`; a `?>` inside one closes nothing. */
function phpTokenEnd(source: Buffer, text: string, index: number): number {
  const character = text[index];
  if (character === "'" || character === '"' || character === '`') return phpStringEnd(source, index);
  if (character === '/' && text[index + 1] === '*') {
    const close = text.indexOf('*/', index + 2);
    return close === -1 ? text.length : close + 2;
  }
  if (character === '<' && text.startsWith('<<<', index)) {
    const heredoc = phpHeredocStart.exec(text.slice(index, index + maxRewriteLookaheadBytes));
    return heredoc ? phpHeredocEnd(text, index + heredoc[0].length, heredoc[2]) : index + 3;
  }
  return index + 1;
}

/** Reads PHP code from `start` up to the `?>` that closes it, and masks that tag and a comment it cuts short. */
function maskPhpCode(source: Buffer, text: string, input: Buffer, start: number): { end: number; closed: boolean } {
  let index = start;
  while (index < text.length) {
    if (text.startsWith('?>', index)) {
      input[index] = ';'.charCodeAt(0);
      input[index + 1] = spaceByte;
      return { end: index + 2, closed: true };
    }
    if (startsPhpLineComment(text, index)) {
      const commentEnd = phpLineCommentEnd(text, index);
      // `?>` ends the comment too; the statement terminator must not stay inside it.
      if (text.startsWith('?>', commentEnd)) blankPhpText(input, index, commentEnd);
      index = commentEnd;
    } else {
      index = phpTokenEnd(source, text, index);
    }
  }
  return { end: index, closed: false };
}

/**
 * A PHP template read as plain PHP, keeping every line and byte offset: text outside `<?php ... ?>` and `<?= ... ?>`
 * becomes spaces, each open tag becomes spaces, and each `?>` becomes `; ` because closing PHP mode ends a statement.
 * Undefined when the file has no inline text to mask.
 */
export function maskPhpTemplate(source: Buffer): Buffer | undefined {
  const text = source.toString('latin1');
  const input = Buffer.from(source);
  let masked = false;
  let index = 0;
  while (index < text.length) {
    // Inline text up to the next `<?php` or `<?=`.
    const open = phpOpenTagStart(text, index);
    if (source.subarray(index, open).some((byte) => !isAsciiWhitespace(byte))) masked = true;
    const codeStart = open === text.length ? open : open + (text[open + 2] === '=' ? 3 : 5);
    blankPhpText(input, index, codeStart);
    const code = maskPhpCode(source, text, input, codeStart);
    if (code.closed) masked = true;
    index = code.end;
  }
  return masked ? input : undefined;
}

function withOriginalText(matches: AstGrepMatch[], original: Buffer): AstGrepMatch[] {
  // The original text is still used for rules that compare source verbatim.
  for (const match of matches) {
    const { start, end } = match.range.byteOffset;
    match.text = original.toString('utf8', start, end);
  }
  return matches.filter((match) => !compatibilityMatch(match));
}

async function retryCompatibility(
  binary: string,
  config: string,
  rules: (language: string) => Promise<string>,
  filename: string,
  evidence: readonly AstGrepMatch[],
): Promise<AstGrepMatch[] | undefined> {
  const language = evidence.find(syntaxError)?.language;
  if (
    language !== 'Java' &&
    language !== 'CSharp' &&
    language !== 'Php' &&
    !(language && language in grammarGapCandidates)
  )
    return;
  let original: Buffer;
  try {
    original = readBoundedSourceBytes(filename, language);
  } catch (error) {
    // Keep the original parse error when a compatibility retry would exceed the source limit.
    if (error instanceof RangeError) return;
    throw error;
  }
  if (language === 'Php') {
    // A single pass: a masked file holds no inline text, so masking it again would blank its code.
    const input = maskPhpTemplate(original);
    const matches = input && (await scanInput(binary, config, await rules(language), input));
    return matches && !matches.some(syntaxError) ? withOriginalText(matches, original) : undefined;
  }
  let source: Buffer = original;
  let pending = evidence;
  let inlineRules: string | undefined;
  // Standalone scanners initially collect parse errors only. Ask for candidates on the failed
  // file rather than streaming every Go "new" identifier in a normal scan.
  const candidate = grammarGapCandidate(language);
  if (candidate && !evidence.some((match) => candidateIds.has(match.ruleId))) {
    const probed = await scanInput(binary, config, JSON.stringify(candidate), original);
    if (!probed || (!probed.length && language !== 'Go')) return;
    pending = [...evidence, ...probed];
  }
  for (let round = 0; round < maxRetryRounds; round++) {
    const input = applyRewrites(language, pending, source);
    if (!input) return;
    if (inlineRules === undefined) {
      inlineRules = await rules(language);
      if (language === 'CSharp') inlineRules += '\n---\n' + JSON.stringify(csharpMissingAssignmentValue);
    }
    const matches = await scanInput(binary, config, inlineRules, input);
    if (!matches) return;
    if (!matches.some(syntaxError)) return withOriginalText(matches, original);
    // Error recovery can swallow a later candidate into an ERROR node; the retried tree exposes it.
    source = input;
    pending = matches.filter(compatibilityMatch);
  }
  return;
}

/** Retries only the affected file and keeps each line and byte offset. */
async function scanInput(
  binary: string,
  config: string,
  inlineRules: string,
  input: Buffer,
): Promise<AstGrepMatch[] | undefined> {
  const child = spawn(
    binary,
    [
      'scan',
      '--config',
      config,
      '--inline-rules',
      inlineRules,
      '--custom-languages',
      'ignore',
      '--json=stream',
      '--stdin',
    ],
    { windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] },
  );
  child.stdin.on('error', () => {});
  child.stderr.resume();
  child.stdin.end(input);
  const matches: AstGrepMatch[] = [];
  let code: unknown;
  try {
    const [closeArguments] = await Promise.all([once(child, 'close'), readMatches(child.stdout, matches)]);
    [code] = closeArguments;
  } catch (error) {
    if (child.exitCode === null && child.signalCode === null) child.kill();
    throw error;
  }
  return code === 0 ? matches : undefined;
}

export {
  csharpCandidate,
  csharpMissingRightSide,
  grammarGapCandidate,
  syntaxError,
  compatibilityMatch,
  retryCompatibility,
};
