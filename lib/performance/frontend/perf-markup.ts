// The performance checks of markup files outside the TypeScript program: Vue templates, Svelte components and HTML
// app shells.
import path from 'node:path';
import { withReviewedReasons } from '../../accessibility/template-file.js';
import { templateDocument } from '../../accessibility/template-elements.js';
import type { Finding } from '../../shared/types.js';
import { isHtmlShell, renderBlockingScriptFindings } from './html-render-blocking.js';
import { svelteEachFindings } from './svelte-each-keys.js';
import { scanVueTracking } from './template-tracking.js';

function isPerfMarkupFile(file: string): boolean {
  const extension = path.extname(file).toLowerCase();
  return extension === '.vue' || extension === '.svelte' || isHtmlShell(file);
}

function scanPerfMarkup(file: string, text: string): { findings: Finding[] } {
  const extension = path.extname(file).toLowerCase();
  if (extension === '.vue') return scanVueTracking(file, text);
  const findings =
    extension === '.svelte'
      ? [...svelteEachFindings(file, text), ...renderBlockingScriptFindings(templateDocument(file, text, 'svelte'))]
      : renderBlockingScriptFindings(templateDocument(file, text, 'html'));
  return { findings: withReviewedReasons(text, findings) };
}

export { isPerfMarkupFile, scanPerfMarkup };
