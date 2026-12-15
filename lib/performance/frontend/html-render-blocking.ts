// frontend-render-blocking-script in markup: a classic `<script src>` in the `<head>` of an HTML app shell
// (`index.html`, SvelteKit's `src/app.html`) or in a Svelte `<svelte:head>`.
import path from 'node:path';
import { attributeNamed } from '../../accessibility/markup.js';
import { lineStartOffsets } from '../../accessibility/template-elements.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from '../../accessibility/markup.js';
import type { Finding } from '../../shared/types.js';

// `type` values that still run as a classic script (the HTML standard's JavaScript MIME type essences); modules are
// deferred and data blocks never run.
const CLASSIC_SCRIPT_TYPES: ReadonlySet<string> = new Set([
  'application/ecmascript',
  'application/javascript',
  'application/x-ecmascript',
  'application/x-javascript',
  'text/ecmascript',
  'text/javascript',
  'text/javascript1.0',
  'text/javascript1.1',
  'text/javascript1.2',
  'text/javascript1.3',
  'text/javascript1.4',
  'text/javascript1.5',
  'text/jscript',
  'text/livescript',
  'text/x-ecmascript',
  'text/x-javascript',
]);
// Browsers that run modules skip a `nomodule` script entirely, so it blocks only legacy browsers.
const NON_BLOCKING_FLAGS = ['async', 'defer', 'nomodule'];
// The body can appear inside the parsed head when the closing head tag was omitted.
const OUTSIDE_HEAD_CONTAINERS: ReadonlySet<string> = new Set(['body', 'noscript', 'template']);
const HEAD_TAGS: ReadonlySet<string> = new Set(['head', 'svelte:head']);
// HTML metadata elements allowed inside `<head>`; any other element implicitly closes `<head>` and opens `<body>`.
const HEAD_CONTENT_TAGS: ReadonlySet<string> = new Set([
  'base',
  'link',
  'meta',
  'noscript',
  'script',
  'style',
  'template',
  'title',
]);

type OmittedAttribute = (source: MarkupAttribute) => boolean;

const ASCII_WHITESPACE_EDGES = /^[\t\n\f\r ]+|(?<![\t\n\f\r ])[\t\n\f\r ]+$/g;

function isClassicScriptType(mimeType: string): boolean {
  return CLASSIC_SCRIPT_TYPES.has(mimeType.replaceAll(ASCII_WHITESPACE_EDGES, '').toLowerCase());
}

function hasScriptUrl(element: MarkupElement, omittedAttribute: OmittedAttribute): boolean {
  const source = attributeNamed(element, 'src');
  if (!source) return false;
  return source.value.kind === 'static' ? source.value.text.trim() !== '' : !omittedAttribute(source);
}

function isBlockingScript(element: MarkupElement, omittedAttribute: OmittedAttribute): boolean {
  if (element.tagName !== 'script' || element.hasSpreadAttributes || !hasScriptUrl(element, omittedAttribute))
    return false;
  if (
    NON_BLOCKING_FLAGS.some((flag) => {
      const attribute = attributeNamed(element, flag);
      return attribute !== undefined && !omittedAttribute(attribute);
    })
  )
    return false;
  const type = attributeNamed(element, 'type')?.value;
  if (type !== undefined) return type.kind === 'static' && (type.text === '' || isClassicScriptType(type.text));
  const language = attributeNamed(element, 'language')?.value;
  if (language === undefined) return true;
  return language.kind === 'static' && (language.text === '' || isClassicScriptType(`text/${language.text}`));
}

function* headScripts(
  elements: readonly MarkupElement[],
  inHead: boolean,
  inHtmlHead: boolean,
  omittedAttribute: OmittedAttribute,
): Generator<MarkupElement> {
  for (const element of elements) {
    if (inHtmlHead && !HEAD_CONTENT_TAGS.has(element.tagName)) return;
    if (OUTSIDE_HEAD_CONTAINERS.has(element.tagName)) continue;
    if (inHead && isBlockingScript(element, omittedAttribute)) yield element;
    const isHtmlHead = element.tagName === 'head';
    const nextInHead = inHead || HEAD_TAGS.has(element.tagName);
    yield* headScripts(element.children, nextInHead, isHtmlHead, omittedAttribute);
  }
}

// A script-only document has no visible body whose paint can be delayed. Check the
// source too, since the element tree alone cannot distinguish bare body text.
const SCRIPT_ONLY_DOCUMENT =
  /^\s*(?:<!doctype\s+html>\s*)?<html>\s*<head>\s*<script\s[^>]*>\s*<\/script>\s*<\/head>\s*<\/html>\s*$/i;

function shellContext(document: MarkupDocument): (script: MarkupElement) => string | undefined {
  if (SCRIPT_ONLY_DOCUMENT.test(document.text))
    return () => 'This document contains only a script and has no visible page content waiting to render.';
  const html = document.roots.find((element) => element.tagName === 'html');
  const head = html?.children.find((element) => element.tagName === 'head');
  const title = head?.children.find((element) => element.tagName === 'title')?.staticText;
  if (!title || !/\bplayground\b/i.test(title)) return () => undefined;
  return (script) => {
    const source = attributeNamed(script, 'src')?.value;
    if (source?.kind === 'static' && /^(?:\.\/)?playground\//i.test(source.text))
      return 'This page loads a local playground script. Check whether the playground is deployed publicly.';
  };
}

/** The render-blocking head scripts of an HTML shell or a Svelte component. */
function renderBlockingScriptFindings(document: MarkupDocument): Finding[] {
  const starts = path.extname(document.file).toLowerCase() === '.svelte' ? lineStartOffsets(document.text) : undefined;
  // The normalized value marks a Svelte expression as dynamic. Inspect its raw value for literal omission only.
  const omittedUrl = /\s*=\s*(["']?)\{\s*(?:null|undefined|""|''|``)\s*\}\1(?=[\s/>]|$)/y;
  const omittedFlag = /\s*=\s*(["']?)\{\s*false\s*\}\1(?=[\s/>]|$)/y;
  const omittedAttribute: OmittedAttribute = ({ name, line, column, value }) => {
    if (!starts || value.kind !== 'dynamic') return false;
    const omitted = name === 'src' ? omittedUrl : omittedFlag;
    omitted.lastIndex = starts[line - 1] + column - 1 + name.length;
    return omitted.test(document.text);
  };
  const contextualReason = shellContext(document);
  return Array.from(headScripts(document.roots, false, false, omittedAttribute), (script) => ({
    contextualReason: contextualReason(script),
    file: document.file,
    line: script.line,
    column: script.column,
    ruleId: 'frontend-render-blocking-script',
    message:
      'This `<script src>` in the document head has no `async`, `defer` or `type="module"`, so the browser stops parsing the page and paints nothing until the script has downloaded and run, on every page load. Add `defer` (keeps execution order) or `async`, or load it as a module.',
  }));
}

export { renderBlockingScriptFindings };
