// frontend-render-blocking-script in markup: a classic `<script src>` in the `<head>` of an HTML app shell
// (`index.html`, SvelteKit's `src/app.html`) or in a Svelte `<svelte:head>`.
import path from 'node:path';
import { attributeNamed } from '../../accessibility/markup.js';
import type { MarkupDocument, MarkupElement } from '../../accessibility/markup.js';
import type { Finding } from '../../shared/types.js';

// `type` values that still run as a classic script (the HTML standard's JavaScript MIME type essences); modules are
// deferred and data blocks never run.
const CLASSIC_SCRIPT_TYPES: ReadonlySet<string> = new Set([
  '',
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
// Content that never runs as the page's own head: fallback markup and inert templates.
const INERT_CONTAINERS: ReadonlySet<string> = new Set(['noscript', 'template']);
const HEAD_TAGS: ReadonlySet<string> = new Set(['head', 'svelte:head']);

/** `index.html` anywhere, and SvelteKit's `src/app.html`: the shells a single-page or SvelteKit app is served in. */
function isHtmlShell(file: string): boolean {
  const name = path.basename(file).toLowerCase();
  return name === 'index.html' || (name === 'app.html' && path.basename(path.dirname(path.resolve(file))) === 'src');
}

function hasScriptUrl(element: MarkupElement): boolean {
  const source = attributeNamed(element, 'src')?.value;
  return source !== undefined && (source.kind !== 'static' || source.text.trim() !== '');
}

function isBlockingScript(element: MarkupElement): boolean {
  if (element.tagName !== 'script' || element.hasSpreadAttributes || !hasScriptUrl(element)) return false;
  if (NON_BLOCKING_FLAGS.some((flag) => attributeNamed(element, flag))) return false;
  const type = attributeNamed(element, 'type')?.value;
  return type === undefined || (type.kind === 'static' && CLASSIC_SCRIPT_TYPES.has(type.text.trim().toLowerCase()));
}

function* headScripts(elements: readonly MarkupElement[], inHead: boolean): Generator<MarkupElement> {
  for (const element of elements) {
    if (INERT_CONTAINERS.has(element.tagName)) continue;
    if (inHead && isBlockingScript(element)) yield element;
    yield* headScripts(element.children, inHead || HEAD_TAGS.has(element.tagName));
  }
}

/** The render-blocking head scripts of an HTML shell or a Svelte component. */
function renderBlockingScriptFindings(document: MarkupDocument): Finding[] {
  return Array.from(headScripts(document.roots, false), (script) => ({
    file: document.file,
    line: script.line,
    column: script.column,
    ruleId: 'frontend-render-blocking-script',
    message:
      'This `<script src>` in the document head has no `async`, `defer` or `type="module"`, so the browser stops parsing the page and paints nothing until the script has downloaded and run, on every page load. Add `defer` (keeps execution order) or `async`, or load it as a module.',
  }));
}

export { isHtmlShell, renderBlockingScriptFindings };
