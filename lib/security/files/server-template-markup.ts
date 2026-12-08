// Raw (unescaped) output markers of server-side template engines for template-raw-html-binding:
// ejs `<%-`, eta `<%~`, Handlebars and Mustache `{{{` and `{{&`, Nunjucks `| safe`, Pug `!=` and `!{`.
import path from 'node:path';
import ts from 'typescript';
import type { FileFinding } from '../types/file-finding.js';
import { readHandlebars } from './server-template-handlebars.js';
import { readPug } from './server-template-pug.js';
import {
  blank,
  closingQuote,
  delimited,
  type RawOutput,
  unquotedIndexOf,
  withoutStrings,
} from './server-template-text.js';

interface Engine {
  read: (text: string) => RawOutput[];
  isExempt: (expression: string) => boolean;
}

// Layouts insert the already rendered page under these names: express-ejs-layouts and
// express-handlebars `body`, eta `it.body`, Eleventy `content`.
const layoutValues = new Set(['body', 'content', 'it.body', 'locals.body']);
// Pug has no layout local; Eleventy still passes `content` to Pug layouts. Express 2 Jade layouts used `body`.
const pugLayoutValues = new Set(['content']);
// Partial and layout helpers return markup rendered by the engine itself, already escaped.
const layoutHelpers = new Set(['block', 'defineContent', 'include', 'includeAsync', 'includeFile', 'partial']);
const sanitizerNames = new Set(['filterXSS', 'sanitize', 'sanitizeHtml', 'xss']);
const quotedLiteral = /^(?:'[^']*'|"[^"]*")$/;
// Nunjucks' built-in `escape` (alias `e`) HTML-escapes the value before `safe` marks it.
const nunjucksSanitizingFilters = new Set([...sanitizerNames, 'e', 'escape']);

function tagOutputs(text: string, opener: RegExp, closer: RegExp): RawOutput[] {
  return delimited(text, opener, closer).map(({ offset, body }) => ({ offset, expression: body.trim() }));
}

function collect(text: string, pattern: RegExp): RawOutput[] {
  return [...text.matchAll(pattern)].map((match) => ({
    offset: match.index,
    expression: (match[1] ?? match[2] ?? '').trim(),
  }));
}

function readEjs(text: string): RawOutput[] {
  return tagOutputs(blank(text, /<%#/g, /%>/g), /<%-/g, /[-_]?%>/g);
}

const etaTagHeader = /<%[-_]?\s*(~)?/y;

// Eta ends a tag at the first `%>` outside strings and `/* */` comments, so a marker inside another
// tag's string or comment is not a tag. An unclosed tag or string ends the scan, as Eta rejects it.
function etaTagEnd(text: string, start: number): number {
  for (let index = start; index < text.length; index++) {
    const character = text[index];
    if (character === '%' && text[index + 1] === '>') return index;
    if (character === '"' || character === "'" || character === '`') index = closingQuote(text, index);
    else if (character === '/' && text[index + 1] === '*') {
      const commentEnd = text.indexOf('*/', index + 2);
      index = commentEnd < 0 ? -1 : commentEnd + 1;
    }
    if (index < 0) return -1;
  }
  return -1;
}

// In eta `<%-` only trims whitespace; `~` is the raw output prefix. `<%/* ... */%>` is a comment.
function readEta(text: string): RawOutput[] {
  const outputs: RawOutput[] = [];
  for (let open = text.indexOf('<%'); open >= 0;) {
    etaTagHeader.lastIndex = open;
    const header = etaTagHeader.exec(text);
    const bodyStart = open + (header?.[0].length ?? 2);
    const close = etaTagEnd(text, bodyStart);
    if (close < 0) break;
    if (header?.[1])
      outputs.push({ offset: open, expression: text.slice(bodyStart, close).replace(/[-_]$/, '').trim() });
    open = text.indexOf('<%', close + 2);
  }
  return outputs;
}

function readMustache(text: string): RawOutput[] {
  const visible = blank(text, /\{\{!/g, /\}\}/g);
  // A set-delimiter tag changes the markers for the rest of the file.
  const delimiterChange = visible.indexOf('{{=');
  const scanned = delimiterChange < 0 ? visible : visible.slice(0, delimiterChange);
  return collect(scanned, /\{\{\{([^{}]*?)\}\}\}|\{\{&([^{}]*?)\}\}/g);
}

const nunjucksTagStart = /\{[{%#]/g;
const nunjucksLiteralBlock = /^-?\s*(raw|verbatim)\s*-?$/;

// The end of a `{% %}` statement, or of the `{% raw %}`/`{% verbatim %}` block it opens; -1 when it never closes.
function nunjucksStatementEnd(text: string, bodyStart: number): number {
  const close = unquotedIndexOf(text, '%}', bodyStart);
  if (close < 0) return -1;
  const literalBlock = nunjucksLiteralBlock.exec(text.slice(bodyStart, close))?.[1];
  if (!literalBlock) return close + 2;
  const endTag = new RegExp(String.raw`\{%-?\s*end${literalBlock}\s*-?%\}`, 'g');
  endTag.lastIndex = close + 2;
  const end = endTag.exec(text);
  return end ? end.index + end[0].length : -1;
}

// One forward pass over `{{ }}` output, `{% %}` statements and `{# #}` comments, as Nunjucks' lexer reads
// them: a tag-shaped string inside a statement or comment is not output, and `}}` in a quoted string does
// not end a tag.
function readNunjucks(text: string): RawOutput[] {
  const outputs: RawOutput[] = [];
  nunjucksTagStart.lastIndex = 0;
  for (let open = nunjucksTagStart.exec(text); open; open = nunjucksTagStart.exec(text)) {
    const bodyStart = open.index + 2;
    if (open[0] !== '{{') {
      const end = open[0] === '{%' ? nunjucksStatementEnd(text, bodyStart) : text.indexOf('#}', bodyStart);
      if (end < 0) break;
      // A statement end is past its `%}`; a comment end is its `#}`, which cannot start another tag.
      nunjucksTagStart.lastIndex = end;
      continue;
    }
    const close = unquotedIndexOf(text, '}}', bodyStart);
    if (close < 0) break;
    nunjucksTagStart.lastIndex = close + 2;
    const body = text.slice(bodyStart, close).replace(/^-/, '').replace(/-$/, '');
    const safeFilter = /\|\s*safe\b/.exec(withoutStrings(body));
    if (safeFilter) outputs.push({ offset: open.index, expression: body.slice(0, safeFilter.index).trim() });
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

// ejs and eta (and Pug, with its own layout names) output JavaScript expressions.
function isExemptScript(expression: string, layouts: ReadonlySet<string> = layoutValues): boolean {
  if (layouts.has(expression)) return true;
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
    filters.some((filter) => nunjucksSanitizingFilters.has(/^\s*(\w+)/.exec(filter)?.[1] ?? '')) ||
    isExemptScript(expression.slice(0, firstFilter).trim())
  );
}

// Handlebars tags start with a value path or a helper name.
function isExemptHandlebars(expression: string): boolean {
  if (quotedLiteral.test(expression)) return true;
  // A root subexpression `(sanitize value)` calls the helper like a plain `sanitize value`.
  const head = expression.replace(/^\(\s*/, '').split(/\s+/)[0];
  return layoutValues.has(head) || layoutHelpers.has(head) || head.startsWith('_sections.') || sanitizerNames.has(head);
}

// Mustache has no helpers: a tag is a context lookup, so only the layout body name is exempt.
function isExemptMustache(expression: string): boolean {
  return expression === 'body';
}

const javascriptEngine = (read: Engine['read']): Engine => ({
  read,
  isExempt: (expression) => isExemptScript(expression),
});
const handlebarsEngine: Engine = { read: readHandlebars, isExempt: isExemptHandlebars };
const nunjucksEngine: Engine = { read: readNunjucks, isExempt: isExemptNunjucks };
const engines: Record<string, Engine> = {
  '.ejs': javascriptEngine(readEjs),
  '.eta': javascriptEngine(readEta),
  '.handlebars': handlebarsEngine,
  '.hbs': handlebarsEngine,
  '.jade': javascriptEngine(readPug),
  '.mustache': { read: readMustache, isExempt: isExemptMustache },
  '.njk': nunjucksEngine,
  '.nunjucks': nunjucksEngine,
  '.pug': { read: readPug, isExempt: (expression) => isExemptScript(expression, pugLayoutValues) },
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
