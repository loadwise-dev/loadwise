// The performance checks of markup files outside the TypeScript program: Vue templates, Svelte components and HTML
// app shells.
import path from 'node:path';
import { analyzeTemplateFile, isAngularTemplate, withReviewedReasons } from '../../accessibility/template-file.js';
import { isPerfMarkupFile } from '../../accessibility/frontend-detect.js';
import type { MarkupDocument } from '../../accessibility/markup.js';
import { templateDocument } from '../../accessibility/template-elements.js';
import type { Finding } from '../../shared/types.js';
import { renderBlockingScriptFindings } from './html-render-blocking.js';
import { svelteEachFindings } from './svelte-each-keys.js';
import { scanVueTracking } from './template-tracking.js';

function scanPerfMarkup(file: string, text: string): { findings: Finding[]; document?: MarkupDocument } {
  const extension = path.extname(file).toLowerCase();
  if (extension === '.vue') return scanVueTracking(file, text);
  const tags: { content: string; start: number; end: number }[] = [];
  const svelte = extension === '.svelte';
  const document = svelte
    ? templateDocument(file, text, 'svelte', { observers: { svelteTag: (tag) => tags.push(tag) } })
    : templateDocument(file, text, 'html');
  const findings = svelte ? svelteEachFindings(document, tags) : [];
  findings.push(...renderBlockingScriptFindings(document));
  return { findings: withReviewedReasons(text, findings), document };
}

// The editor runs one markup task when both checkers are selected. Reuse the parser's
// document for both rule sets, except when an app shell needs Angular's distinct dialect.
function scanEditorMarkup(file: string, text: string) {
  if (!isPerfMarkupFile(file)) return analyzeTemplateFile(file, text);
  const { document, findings } = scanPerfMarkup(file, text);
  if (!document) return { findings };
  const angular = file.toLowerCase().endsWith('.html') && isAngularTemplate(file);
  const accessibility = analyzeTemplateFile(file, text, angular ? undefined : document);
  return { ...accessibility, findings: [...accessibility.findings, ...findings] };
}

export { scanPerfMarkup, scanEditorMarkup };
