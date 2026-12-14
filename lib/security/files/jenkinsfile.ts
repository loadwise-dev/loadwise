// Jenkinsfile checks for Groovy GString interpolation into shell steps (sh, bat, powershell,
// pwsh). Groovy substitutes `${...}` in a double-quoted string before the shell runs, so a branch
// name, pull request title or build parameter becomes shell code, and a bound credential reaches the
// process command line. A single-quoted script lets the shell read the variable at run time instead.
import type { FileFinding } from '../types/file-finding.js';

const jenkinsfileName = /^(?:Jenkinsfile(?:\..+)?|.+\.jenkinsfile)$/i;
const shellSteps = new Set(['sh', 'bat', 'powershell', 'pwsh']);
// Environment variables whose value the author of a branch, tag or pull request chooses.
const untrustedEnvironment = new Set([
  'BRANCH_NAME',
  'CHANGE_AUTHOR',
  'CHANGE_AUTHOR_DISPLAY_NAME',
  'CHANGE_AUTHOR_EMAIL',
  'CHANGE_BRANCH',
  'CHANGE_FORK',
  'CHANGE_TITLE',
  'GIT_BRANCH',
  'TAG_NAME',
]);
// Binding arguments that name a variable holding a secret. Usernames, key file paths and access key
// ids are not secret values.
const secretVariableKeys = new Set(['variable', 'passwordVariable', 'passphraseVariable', 'secretKeyVariable']);
// Bindings whose `variable` holds a file path, not the secret itself.
const pathBindings = new Set(['file', 'zip']);
const environmentReference = /(?<![\w.$])(?:env\s*\.\s*|env\s*\[\s*['"])?([A-Za-z_]\w*)/g;
const parameterReference = /(?<![\w.$])params\s*(?:\??\.\s*|\[\s*['"])([A-Za-z_]\w*)/g;
// An expression that compares or converts the value yields a fixed word or a number. Top-level
// ternaries are split into their results first, so `?` only matches one nested in brackets.
const derivedValue = /==|!=|=~|\?(?![.:])|\.(?:toInteger|toBoolean|size|length|isEmpty)\s*\(|\binstanceof\b/;
// A ternary nested in brackets can still return the credential, so only comparisons and size or type checks hide it.
const derivedFromCredential = /==|!=|=~|\.(?:toInteger|toBoolean|size|length|isEmpty)\s*\(|\binstanceof\b/;
// Boolean and choice parameters can only take values the pipeline declares.
const constrainedParameter = /\b(?:booleanParam|choice)\s*\(([^()]*)\)/g;
const parameterName = /\bname\s*:\s*['"]([\w.-]+)['"]/;
const maxNesting = 16;
// Bounds on per-step work, far above real pipelines, so crafted nesting cannot make the scan quadratic.
const maxArgumentTokens = 2000;
const maxScopeDepth = 64;

interface Interpolation {
  expression: string;
  offset: number;
}

interface Token {
  kind: 'ident' | 'string' | 'number' | 'punct' | 'newline';
  text: string;
  offset: number;
  interpolations?: Interpolation[];
}

function isJenkinsfile(file: string): boolean {
  return jenkinsfileName.test(file.split(/[\\/]/).at(-1) ?? '');
}

// Index after a single-quoted string that starts at start; it ends at a line break when unterminated.
function singleQuotedEnd(text: string, start: number): number {
  for (let index = start + 1; index < text.length; index++) {
    if (text[index] === '\\') index++;
    else if (text[index] === "'" || text[index] === '\n') return index + 1;
  }
  return text.length;
}

// Index after a `${ ... }` expression, honouring nested braces and strings.
function interpolationEnd(text: string, start: number, nesting: number): number {
  let braces = 1;
  let index = start;
  while (index < text.length) {
    const char = text[index];
    if (char === "'") {
      index = singleQuotedEnd(text, index);
      continue;
    }
    if (char === '"' && nesting < maxNesting) {
      index = readGString(text, index, nesting + 1).end;
      continue;
    }
    if (char === '{') braces++;
    else if (char === '}' && --braces === 0) return index + 1;
    index++;
  }
  return index;
}

// Reads a double-quoted or triple-double-quoted GString and its interpolations.
function readGString(text: string, start: number, nesting: number) {
  const triple = text.startsWith('"""', start);
  const interpolations: Interpolation[] = [];
  const contentStart = start + (triple ? 3 : 1);
  let index = contentStart;
  while (index < text.length) {
    const char = text[index];
    if (triple ? text.startsWith('"""', index) : char === '"') {
      return { end: index + (triple ? 3 : 1), value: text.slice(contentStart, index), interpolations };
    }
    if (!triple && char === '\n') break;
    if (char === '\\') {
      index += 2;
      continue;
    }
    if (char === '$' && text[index + 1] === '{') {
      const end = interpolationEnd(text, index + 2, nesting);
      interpolations.push({ expression: text.slice(index + 2, end - 1), offset: index });
      index = end;
      continue;
    }
    const shortForm = char === '$' ? /[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*/y : undefined;
    if (shortForm) {
      shortForm.lastIndex = index + 1;
      const match = shortForm.exec(text);
      if (match) {
        interpolations.push({ expression: match[0], offset: index });
        index += 1 + match[0].length;
        continue;
      }
    }
    index++;
  }
  return { end: index, value: text.slice(contentStart, index), interpolations };
}

// Index after whitespace or a comment at index, or undefined when neither starts there.
function triviaEnd(text: string, index: number): number | undefined {
  const char = text[index];
  if (char === ' ' || char === '\t' || char === '\r') return index + 1;
  if (char !== '/') return undefined;
  if (text[index + 1] === '/') {
    const end = text.indexOf('\n', index);
    return end === -1 ? text.length : end;
  }
  if (text[index + 1] !== '*') return undefined;
  const end = text.indexOf('*/', index + 2);
  return end === -1 ? text.length : end + 2;
}

// A triple-quoted string, a single-quoted string or an interpolating GString starting at start.
function stringToken(text: string, start: number): { end: number; token: Token } | undefined {
  if (text.startsWith("'''", start)) {
    const close = text.indexOf("'''", start + 3);
    const end = close === -1 ? text.length : close + 3;
    return { end, token: { kind: 'string', text: text.slice(start + 3, end - 3), offset: start } };
  }
  if (text[start] === "'") {
    const end = singleQuotedEnd(text, start);
    return { end, token: { kind: 'string', text: text.slice(start + 1, end - 1), offset: start } };
  }
  if (text[start] !== '"') return undefined;
  const { end, value, interpolations } = readGString(text, start, 0);
  return { end, token: { kind: 'string', text: value, offset: start, interpolations } };
}

function wordKind(char: string): Token['kind'] {
  if (/[A-Za-z_$]/.test(char)) return 'ident';
  return char >= '0' && char <= '9' ? 'number' : 'punct';
}

// An identifier, a number or one punctuation character starting at start.
function wordToken(text: string, start: number): { end: number; token: Token } {
  const kind = wordKind(text[start]);
  if (kind === 'punct') return { end: start + 1, token: { kind, text: text[start], offset: start } };
  const part = kind === 'ident' ? /[\w$]/ : /[\w.]/;
  let end = start;
  while (end < text.length && part.test(text[end])) end++;
  return { end, token: { kind, text: text.slice(start, end), offset: start } };
}

function tokenize(text: string): Token[] {
  const tokens: Token[] = [];
  let index = text.startsWith('#!') ? Math.max(text.indexOf('\n'), 0) : 0;
  while (index < text.length) {
    if (text[index] === '\n') {
      tokens.push({ kind: 'newline', text: '\n', offset: index++ });
      continue;
    }
    const skipped = triviaEnd(text, index);
    if (skipped !== undefined) {
      index = skipped;
      continue;
    }
    const { end, token } = stringToken(text, index) ?? wordToken(text, index);
    tokens.push(token);
    index = end;
  }
  return tokens;
}

const openers: Record<string, string> = { '(': ')', '[': ']', '{': '}' };

interface Structure {
  // Index of the matching closer for each opener index.
  closing: Map<number, number>;
  // Index of the innermost enclosing `{` for each token, or -1 at the top level.
  enclosingBrace: number[];
}

function structureOf(tokens: readonly Token[]): Structure {
  const closing = new Map<number, number>();
  const enclosingBrace: number[] = [];
  const stack: number[] = [];
  const braces: number[] = [];
  tokens.forEach((token, index) => {
    enclosingBrace.push(braces.at(-1) ?? -1);
    if (token.kind !== 'punct') return;
    if (Object.hasOwn(openers, token.text)) {
      stack.push(index);
      if (token.text === '{') braces.push(index);
      return;
    }
    const open = stack.at(-1);
    if (open === undefined || openers[tokens[open].text] !== token.text) return;
    stack.pop();
    if (token.text === '}') braces.pop();
    closing.set(open, index);
  });
  return { closing, enclosingBrace };
}

function isPunct(token: Token | undefined, text: string): boolean {
  return token?.kind === 'punct' && token.text === text;
}

function nextSignificant(tokens: readonly Token[], start: number): number {
  let index = start;
  while (tokens[index]?.kind === 'newline') index++;
  return index;
}

type Bind = (brace: number, name: string) => void;

// The secret variable names of a withCredentials([...]) { } call at index, bound to its body.
function bindWithCredentials(tokens: readonly Token[], index: number, closing: Map<number, number>, bind: Bind) {
  const argumentsEnd = closing.get(index + 1);
  if (argumentsEnd === undefined || argumentsEnd - index > maxArgumentTokens) return;
  const body = nextSignificant(tokens, argumentsEnd + 1);
  if (!isPunct(tokens[body], '{') || !closing.has(body)) return;
  let binding = '';
  for (let inner = index + 2; inner < argumentsEnd; inner++) {
    const current = tokens[inner];
    if (current.kind === 'ident' && isPunct(tokens[inner + 1], '(')) binding = current.text;
    else if (isPunct(current, '[')) binding = '';
    const value = tokens[inner + 2];
    if (current.kind !== 'ident' || !isPunct(tokens[inner + 1], ':') || value?.kind !== 'string') continue;
    const isPathBinding = current.text === 'variable' && pathBindings.has(binding);
    if (secretVariableKeys.has(current.text) && !isPathBinding && !value.interpolations?.length) bind(body, value.text);
  }
}

// `NAME = credentials('id')` entries of the environment { } block opening at open, bound to brace,
// the block that holds the environment directive.
function bindEnvironmentCredentials(
  tokens: readonly Token[],
  open: number,
  brace: number,
  closing: Map<number, number>,
  bind: Bind,
) {
  const end = closing.get(open);
  if (end === undefined) return;
  let cursor = open + 1;
  while (cursor < end) {
    const inner = cursor++;
    const current = tokens[inner];
    // A nested block belongs to its own scan, so every token is read once.
    const nestedEnd = current.kind === 'punct' ? closing.get(inner) : undefined;
    if (nestedEnd !== undefined) {
      cursor = nestedEnd + 1;
      continue;
    }
    const isCredentialCall =
      current.kind === 'ident' &&
      isPunct(tokens[inner + 1], '=') &&
      tokens[inner + 2]?.text === 'credentials' &&
      isPunct(tokens[inner + 3], '(');
    if (!isCredentialCall) continue;
    bind(brace, current.text);
    bind(brace, current.text + '_PSW');
  }
}

// Names bound by withCredentials([...]) { } and by `NAME = credentials('id')` in an environment
// block, keyed by the index of the brace whose block can read them (-1 for the whole file).
function credentialScopes(tokens: readonly Token[], { closing, enclosingBrace }: Structure): Map<number, Set<string>> {
  const scopes = new Map<number, Set<string>>();
  const bind: Bind = (brace, name) => {
    const names = scopes.get(brace) ?? new Set<string>();
    names.add(name);
    scopes.set(brace, names);
  };
  tokens.forEach((token, index) => {
    if (token.kind !== 'ident') return;
    if (token.text === 'withCredentials' && isPunct(tokens[index + 1], '(')) {
      bindWithCredentials(tokens, index, closing, bind);
      return;
    }
    const open = nextSignificant(tokens, index + 1);
    if (token.text === 'environment' && isPunct(tokens[open], '{'))
      bindEnvironmentCredentials(tokens, open, enclosingBrace[index], closing, bind);
  });
  return scopes;
}

// Whether a credential name is visible at a token: bound for the whole file or by one of its
// enclosing blocks. The blocks are walked per lookup instead of copying their bindings for every
// step, which made many steps under many file-wide bindings quadratic.
function credentialVisibility(
  index: number,
  scopes: Map<number, Set<string>>,
  { enclosingBrace }: Structure,
): (name: string) => boolean {
  return (name) => {
    if (scopes.get(-1)?.has(name)) return true;
    let brace = enclosingBrace[index];
    for (let level = 0; brace !== -1 && level < maxScopeDepth; level++) {
      if (scopes.get(brace)?.has(name)) return true;
      brace = enclosingBrace[brace];
    }
    return false;
  };
}

// The string tokens a shell step runs: positional arguments and `script:`, not `label:` or others.
function scriptStrings(tokens: readonly Token[], step: number, closing: Map<number, number>): Token[] {
  const parenthesized = isPunct(tokens[step + 1], '(');
  const start = step + (parenthesized ? 2 : 1);
  const strings: Token[] = [];
  let depth = 0;
  let key: string | undefined;
  let argumentStart = true;
  const end = Math.min(
    parenthesized ? (closing.get(step + 1) ?? tokens.length) : tokens.length,
    start + maxArgumentTokens,
  );
  for (let index = start; index < end; index++) {
    const token = tokens[index];
    if (!parenthesized && depth === 0 && (token.kind === 'newline' || isPunct(token, ';') || isPunct(token, '}')))
      break;
    if (token.kind === 'newline') continue;
    if (token.kind === 'punct' && Object.hasOwn(openers, token.text)) depth++;
    else if (token.kind === 'punct' && [')', ']', '}'].includes(token.text)) depth--;
    if (depth === 0 && isPunct(token, ',')) {
      key = undefined;
      argumentStart = true;
      continue;
    }
    if (argumentStart && depth === 0 && token.kind === 'ident' && isPunct(tokens[index + 1], ':')) {
      key = token.text;
      index++;
      continue;
    }
    argumentStart = false;
    if (token.kind === 'string' && (key === undefined || key === 'script')) strings.push(token);
  }
  return strings;
}

function isShellStep(tokens: readonly Token[], index: number): boolean {
  const token = tokens[index];
  if (token.kind !== 'ident' || !shellSteps.has(token.text)) return false;
  const previous = tokens[index - 1];
  if (isPunct(previous, '.') || previous?.text === 'def') return false;
  const next = tokens[index + 1];
  return isPunct(next, '(') || next?.kind === 'string' || (next?.kind === 'ident' && isPunct(tokens[index + 2], ':'));
}

function constrainedParameters(text: string): Set<string> {
  const names = new Set<string>();
  for (const [, body] of text.matchAll(constrainedParameter)) {
    const name = parameterName.exec(body)?.[1];
    if (name) names.add(name);
  }
  return names;
}

// Index after the quoted string that starts at start, honouring backslash escapes.
function quotedEnd(expression: string, start: number): number {
  for (let index = start + 1; index < expression.length; index++) {
    if (expression[index] === '\\') index++;
    else if (expression[index] === expression[start]) return index + 1;
  }
  return expression.length;
}

// Ignore literal text when looking for operators and references. Preserve quoted property
// names in bracket access, for example params['TARGET'].
function maskLiteralText(expression: string): string {
  let masked = '';
  let previous = '';
  for (let index = 0; index < expression.length; index++) {
    const char = expression[index];
    if (char === "'" || char === '"') {
      const end = quotedEnd(expression, index);
      masked += previous === '[' ? expression.slice(index, end) : "''";
      index = end - 1;
    } else masked += char;
    if (!/\s/.test(char)) previous = char;
  }
  return masked;
}

// The two results of a top-level `condition ? first : second`, or a nested conditional
// and the rest of the expression when it is part of a larger value.
// Strings and brackets are skipped, and `?.`, `?[` and the Elvis `?:` are not ternaries.
function ternaryBranches(expression: string): [string, string] | undefined {
  let depth = 0;
  let question = -1;
  let open = 0;
  let cursor = 0;
  let groupStart = -1;
  let nested: [string, string] | undefined;
  while (cursor < expression.length) {
    const index = cursor++;
    const char = expression[index];
    if (char === "'" || char === '"') cursor = quotedEnd(expression, index);
    else if ('([{'.includes(char)) {
      if (!depth) groupStart = index;
      depth++;
    } else if (')]}'.includes(char)) {
      depth--;
      if (depth || nested || groupStart < 0) continue;
      const group = expression.slice(groupStart + 1, index);
      if (group.includes('?')) nested = [expression.slice(0, groupStart) + expression.slice(cursor), group];
    } else if (depth !== 0) continue;
    else if (char === '?' && '.[:'.includes(expression[cursor] ?? '.')) cursor++;
    else if (char === '?') {
      if (question < 0) question = index;
      open++;
    } else if (char === ':' && question >= 0 && --open === 0)
      return [expression.slice(question + 1, index), expression.slice(index + 1)];
  }
  return nested;
}

// The expression without parentheses around all of it, as in `(a ? b : c)`.
function withoutOuterParentheses(expression: string): string {
  const trimmed = expression.trim();
  if (!trimmed.startsWith('(')) return trimmed;
  let depth = 0;
  let cursor = 0;
  while (cursor < trimmed.length) {
    const index = cursor++;
    const char = trimmed[index];
    if (char === "'" || char === '"') cursor = quotedEnd(trimmed, index);
    else if (char === '(') depth++;
    else if (char === ')' && --depth === 0) return index === trimmed.length - 1 ? trimmed.slice(1, -1) : trimmed;
  }
  return trimmed;
}

// The expressions whose value an interpolation can produce: each result of a ternary, but not its
// condition, which only picks one of them. Splitting stops after maxNesting results.
function resultExpressions(expression: string): string[] {
  const results: string[] = [];
  const pending = [maskLiteralText(expression)];
  for (let next = pending.pop(); next !== undefined; next = pending.pop()) {
    const branches =
      results.length + pending.length < maxNesting ? ternaryBranches(withoutOuterParentheses(next)) : undefined;
    if (branches) pending.push(branches[1], branches[0]);
    else results.push(next);
  }
  return results;
}

function untrustedReference(expression: string, constrained: ReadonlySet<string>): string | undefined {
  if (derivedValue.test(expression)) return undefined;
  for (const [, name] of expression.matchAll(parameterReference)) {
    if (!constrained.has(name)) return `params.${name}`;
  }
  for (const [whole, name] of expression.matchAll(environmentReference)) {
    if (untrustedEnvironment.has(name)) return whole.startsWith('env') ? `env.${name}` : name;
  }
  return undefined;
}

function boundCredential(expression: string, isVisible: (name: string) => boolean): string | undefined {
  for (const [, name] of expression.matchAll(environmentReference)) if (isVisible(name)) return name;
  return undefined;
}

function positionOf(lineStarts: readonly number[], offset: number) {
  let low = 0;
  let high = lineStarts.length - 1;
  while (low < high) {
    const middle = (low + high + 1) >> 1;
    if (lineStarts[middle] <= offset) low = middle;
    else high = middle - 1;
  }
  return { line: low + 1, column: offset - lineStarts[low] + 1 };
}

function checkJenkinsfile(text: string): FileFinding[] {
  const tokens = tokenize(text);
  const structure = structureOf(tokens);
  const scopes = credentialScopes(tokens, structure);
  const constrained = constrainedParameters(text);
  const lineStarts = [0];
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1)) lineStarts.push(index + 1);
  const findings: FileFinding[] = [];
  tokens.forEach((token, index) => {
    if (!isShellStep(tokens, index)) return;
    const isVisible = credentialVisibility(index, scopes, structure);
    for (const script of scriptStrings(tokens, index, structure.closing)) {
      for (const { expression, offset } of script.interpolations ?? []) {
        const position = positionOf(lineStarts, offset);
        const results = resultExpressions(expression);
        // A derived value such as ${TOKEN.length()} interpolates a number, not the secret.
        const secret = results
          .map((result) => (derivedFromCredential.test(result) ? undefined : boundCredential(result, isVisible)))
          .find(Boolean);
        if (secret) {
          findings.push({
            ruleId: 'jenkinsfile-credential-interpolation',
            ...position,
            message: `The ${token.text} step interpolates the credential ${secret} with Groovy string interpolation, which puts the secret on the process command line and in the step arguments. Use a single-quoted script and let the shell read $${secret}.`,
          });
          continue;
        }
        const untrusted = results.map((result) => untrustedReference(result, constrained)).find(Boolean);
        if (!untrusted) continue;
        findings.push({
          ruleId: 'jenkinsfile-script-injection',
          ...position,
          message: `The ${token.text} step interpolates ${untrusted} into its script with Groovy string interpolation, so a crafted value runs as a shell command. Use a single-quoted script and read the value from the environment, for example '... "$${untrusted.replace(/^(?:env|params)\./, '')}"'.`,
        });
      }
    }
  });
  return findings;
}

export { checkJenkinsfile, isJenkinsfile };
