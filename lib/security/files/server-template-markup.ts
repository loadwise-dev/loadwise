// Raw (unescaped) output markers of server-side template engines for template-raw-html-binding:
// ejs `<%-`, eta `<%~`, Handlebars and Mustache `{{{` and `{{&`, Nunjucks `| safe`, Pug `!=` and `!{`.
import path from 'node:path';
import ts from 'typescript';
import type { FileFinding } from '../types/file-finding.js';

interface RawOutput {
  offset: number;
  expression: string;
}

interface Engine {
  read: (text: string) => RawOutput[];
  isExempt: (expression: string) => boolean;
}

// Layouts insert the already rendered page under these names: express-ejs-layouts and
// express-handlebars `body`, eta `it.body`, Eleventy `content`.
const layoutValues = new Set(['body', 'content', 'it.body', 'locals.body']);
// Partial and layout helpers return markup rendered by the engine itself, already escaped.
const layoutHelpers = new Set(['block', 'defineContent', 'include', 'includeAsync', 'includeFile', 'partial']);
const sanitizerNames = new Set(['filterXSS', 'sanitize', 'sanitizeHtml', 'xss']);
const quotedLiteral = /^(['"])[^'"]*\1$/;
const pugTagName = /^(?:[A-Za-z][\w:-]*)?(?:[.#][\w-]+)*/;
const quotedString = /'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"/g;

// Replaces comments and literal blocks with spaces so offsets and line numbers stay the same.
function blank(text: string, pattern: RegExp): string {
  return text.replaceAll(pattern, (match) => match.replaceAll(/[^\n]/g, ' '));
}

function collect(text: string, pattern: RegExp): RawOutput[] {
  return [...text.matchAll(pattern)].map((match) => ({
    offset: match.index,
    expression: (match[1] ?? match[2] ?? '').trim(),
  }));
}

function readEjs(text: string): RawOutput[] {
  return collect(blank(text, /<%#[\s\S]*?%>/g), /<%-([\s\S]*?)[-_]?%>/g);
}

// In eta `<%-` only trims whitespace; `~` is the raw output prefix. `<%/* ... */%>` is a comment.
function readEta(text: string): RawOutput[] {
  return collect(blank(text, /<%[-_]?\s*\/\*[\s\S]*?\*\/\s*[-_]?%>/g), /<%[-_]?\s*~([\s\S]*?)[-_]?%>/g);
}

// Handlebars alone has `{{{{raw}}}}` blocks, `\{{` escapes and `~` whitespace control.
function readHandlebars(text: string): RawOutput[] {
  const visible = blank(
    text,
    /\{\{\{\{[^}]*\}\}\}\}[\s\S]*?\{\{\{\{\/[^}]*\}\}\}\}|\{\{~?!--[\s\S]*?--~?\}\}|\{\{~?![\s\S]*?\}\}/g,
  );
  return collect(visible, /(?<![\\{])\{\{\{~?([^{}]*?)~?\}\}\}(?!\})|(?<!\\)\{\{~?&([^{}]*?)~?\}\}/g);
}

function readMustache(text: string): RawOutput[] {
  const visible = blank(text, /\{\{![\s\S]*?\}\}/g);
  // A set-delimiter tag changes the markers for the rest of the file.
  const delimiterChange = visible.indexOf('{{=');
  const scanned = delimiterChange < 0 ? visible : visible.slice(0, delimiterChange);
  return collect(scanned, /\{\{\{([^{}]*?)\}\}\}|\{\{&([^{}]*?)\}\}/g);
}

// String literals are blanked so a `|` inside quotes is not read as a filter.
function withoutStrings(expression: string): string {
  return expression.replaceAll(quotedString, (literal) => ' '.repeat(literal.length));
}

function readNunjucks(text: string): RawOutput[] {
  const visible = blank(text, /\{#[\s\S]*?#\}|\{%-?\s*(raw|verbatim)\s*-?%\}[\s\S]*?\{%-?\s*end\1\s*-?%\}/g);
  const outputs: RawOutput[] = [];
  for (const match of visible.matchAll(/\{\{-?([\s\S]*?)-?\}\}/g)) {
    const safeFilter = /\|\s*safe\b/.exec(withoutStrings(match[1]));
    if (safeFilter) outputs.push({ offset: match.index, expression: match[1].slice(0, safeFilter.index).trim() });
  }
  return outputs;
}

function bracedExpression(line: string, start: number): string | undefined {
  let depth = 1;
  for (let index = start; index < line.length; index++) {
    if (line[index] === '{') depth++;
    if (line[index] === '}' && --depth === 0) return line.slice(start, index);
  }
  return undefined;
}

// The tag name, classes and a balanced `(...)` attribute list; undefined when the list does not close on this line.
function pugTagPrefix(content: string): string | undefined {
  const name = pugTagName.exec(content)?.[0] ?? '';
  if (content[name.length] !== '(') return name;
  const attributes = withoutStrings(content.slice(name.length));
  let depth = 0;
  for (let index = 0; index < attributes.length; index++) {
    if (attributes[index] === '(') depth++;
    if (attributes[index] === ')' && --depth === 0) return content.slice(0, name.length + index + 1);
  }
  return undefined;
}

// Pug text after a tag (and its attributes) can carry `!{...}`; `= ...` and `- ...` lines are code.
function pugLineOutputs(content: string, contentStart: number): RawOutput[] {
  const prefix = pugTagPrefix(content);
  if (prefix === undefined) return [];
  const rest = content.slice(prefix.length);
  const bufferedCode = /^!=[ \t]*(\S.*)$/.exec(rest);
  if (bufferedCode) return [{ offset: contentStart + prefix.length, expression: bufferedCode[1].trim() }];
  if (/^!?=/.test(rest)) return [];
  const outputs: RawOutput[] = [];
  for (const match of rest.matchAll(/(?<!\\)!\{/g)) {
    const expression = bracedExpression(rest, match.index + 2);
    if (expression !== undefined)
      outputs.push({ offset: contentStart + prefix.length + match.index, expression: expression.trim() });
  }
  return outputs;
}

function readPug(text: string): RawOutput[] {
  const outputs: RawOutput[] = [];
  let lineStart = 0;
  // Comments, bare `-` code blocks and `:filter` blocks own their more indented lines.
  let ownerIndent: number | undefined;
  for (const line of text.split('\n')) {
    const content = line.trimStart();
    const indent = line.length - content.length;
    const contentStart = lineStart + indent;
    lineStart += line.length + 1;
    if (!content.trim()) continue;
    if (ownerIndent !== undefined && indent > ownerIndent) continue;
    ownerIndent = /^(\/\/|-\s*$|:)/.test(content) ? indent : undefined;
    if (ownerIndent !== undefined || content.startsWith('-')) continue;
    outputs.push(...pugLineOutputs(content, contentStart));
  }
  return outputs;
}

function calleeName(callee: ts.Expression): string | undefined {
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

function scriptValue(expression: string): ts.Expression | undefined {
  const source = `(${expression.replace(/;\s*$/, '')});`;
  const parsed = ts.createSourceFile('template.ts', source, ts.ScriptTarget.Latest, true);
  const [statement] = parsed.statements;
  if (parsed.parseDiagnostics?.length || parsed.statements.length !== 1 || !ts.isExpressionStatement(statement))
    return undefined;
  let value = ts.skipOuterExpressions(statement.expression);
  if (ts.isAwaitExpression(value)) value = ts.skipOuterExpressions(value.expression);
  // ejs-mate writes `block('head').toString()`.
  if (
    ts.isCallExpression(value) &&
    !value.arguments.length &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'toString'
  )
    value = ts.skipOuterExpressions(value.expression.expression);
  return value;
}

function isExemptScript(expression: string): boolean {
  if (layoutValues.has(expression)) return true;
  const value = scriptValue(expression);
  if (!value) return false;
  if (ts.isStringLiteralLike(value)) return true;
  if (!ts.isCallExpression(value)) return false;
  const name = calleeName(value.expression) ?? '';
  return (ts.isIdentifier(value.expression) && layoutHelpers.has(name)) || sanitizerNames.has(name);
}

// A sanitizing filter anywhere before `| safe` (`html | sanitize | safe`) makes the output reviewed.
function isExemptNunjucks(expression: string): boolean {
  const firstFilter = withoutStrings(expression).indexOf('|');
  if (firstFilter < 0) return isExemptScript(expression);
  const filters = withoutStrings(expression)
    .slice(firstFilter + 1)
    .split('|');
  return (
    filters.some((filter) => sanitizerNames.has(/^\s*(\w+)/.exec(filter)?.[1] ?? '')) ||
    isExemptScript(expression.slice(0, firstFilter).trim())
  );
}

// Handlebars tags start with a value path or a helper name.
function isExemptHandlebars(expression: string): boolean {
  if (quotedLiteral.test(expression)) return true;
  const head = expression.split(/\s+/)[0];
  return layoutValues.has(head) || head.startsWith('_sections.') || sanitizerNames.has(head);
}

// Mustache has no helpers: a tag is a context lookup, so only the layout body name is exempt.
function isExemptMustache(expression: string): boolean {
  return expression === 'body';
}

const javascriptEngine = (read: Engine['read']): Engine => ({ read, isExempt: isExemptScript });
const handlebarsEngine: Engine = { read: readHandlebars, isExempt: isExemptHandlebars };
const nunjucksEngine: Engine = { read: readNunjucks, isExempt: isExemptNunjucks };
const pugEngine = javascriptEngine(readPug);
const engines: Record<string, Engine> = {
  '.ejs': javascriptEngine(readEjs),
  '.eta': javascriptEngine(readEta),
  '.handlebars': handlebarsEngine,
  '.hbs': handlebarsEngine,
  '.jade': pugEngine,
  '.mustache': { read: readMustache, isExempt: isExemptMustache },
  '.njk': nunjucksEngine,
  '.nunjucks': nunjucksEngine,
  '.pug': pugEngine,
};

function engineFor(file: string): Engine | undefined {
  const extension = path.extname(file).toLowerCase();
  return Object.hasOwn(engines, extension) ? engines[extension] : undefined;
}

function isServerTemplateFile(file: string): boolean {
  return engineFor(file) !== undefined;
}

// Readers return outputs in text order, so one forward pass gives every position in linear time.
function positionFinder(text: string): (offset: number) => { line: number; column: number } {
  let line = 1;
  let lineStart = 0;
  let scanned = 0;
  return (offset) => {
    for (; scanned < offset; scanned++) {
      if (text[scanned] !== '\n') continue;
      line++;
      lineStart = scanned + 1;
    }
    return { line, column: offset - lineStart + 1 };
  };
}

function checkServerTemplateMarkup(ruleId: string, file: string, text: string): FileFinding[] {
  const engine = engineFor(file);
  if (!engine) return [];
  const positionAt = positionFinder(text);
  return engine
    .read(text)
    .filter(({ expression }) => expression && !engine.isExempt(expression))
    .map(({ offset }) => ({
      ruleId,
      ...positionAt(offset),
      message: 'This template outputs a value without HTML escaping. Review the value source and sanitization.',
      contextualReason: 'The trust or sanitization of the value could not be established from this template.',
    }));
}

export { checkServerTemplateMarkup, isServerTemplateFile };
