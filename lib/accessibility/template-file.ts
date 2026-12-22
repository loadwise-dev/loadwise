// The accessibility findings of one markup file outside the TypeScript program: .html, .vue or .svelte.
import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import path from 'node:path';
import { reviewMarkers } from '../performance/analysis/review-context.js';
import { isVendoredMinified } from '../shared/analysis/execution-context.js';
import { readBoundedSource } from '../shared/system/component-source.js';
import type { Finding } from '../shared/types.js';
import { collectTemplateUrls } from './angular-styles.js';
import { astroDocument } from './astro-template.js';
import { competingAutofocusFindings } from './autofocus.js';
import { maskJinja } from './jinja-template.js';
import { jinjaHtmlFile } from '../shared/frontend-detect.js';
import type { MarkupAttribute, MarkupDocument } from './markup.js';
import { checkMarkup } from './rules.js';
import {
  TemplateBraceBudgetError,
  TemplateNestingLimitError,
  templateDocument,
  vueBlockDocument,
} from './template-elements.js';
import type { RawHtmlBinding, TemplateObservers } from './template-elements.js';
import { htmlCommentEnd } from './template-source.js';

// A line this long is a bundler's output, not hand-written markup.
const minifiedLineLength = 5000;
const generatedHeaderLength = 2048;
const maxSiblingScriptCount = 50;
// The marker must sit inside one comment: a lazy `[\s\S]*?` would run past a `-->` and let a hand-written page whose
// text says "do not edit" count as generated.
const generatedCommentPattern =
  /<!--(?!-?>)(?:(?!-->)[\s\S])*?(?:@generated|auto-?generated|generated (?:by|automatically|from)|do not (?:edit|modify))(?:(?!-->)[\s\S])*?-->/i;
const generatorMetaPattern = /<meta\s+name\s*=\s*["']generator["']/i;
const minifiedMarkupPattern = /[.-]min\.html?(?:\.(?:jinja|jinja2|j2))?$/i;
const angularComponentTemplatePattern = /\.component\.html?$/i;
const openingTagStartPattern = /^<([A-Za-z][\w-]*)/;
const reviewCommentPattern = /<!--\s*loadwise-reviewed\s+([a-z][a-z0-9-]*)\s+--\s+(\S.*?)(?<!\s)\s*-->/;

function hasMinifiedLine(text: string): boolean {
  let lineStart = 0;
  while (lineStart < text.length) {
    const newline = text.indexOf('\n', lineStart);
    const lineEnd = newline === -1 ? text.length : newline;
    if (lineEnd - lineStart > minifiedLineLength) return true;
    lineStart = lineEnd + 1;
  }
  return false;
}

function isSkippedMarkup(file: string, text: string): boolean {
  if (isVendoredMinified(file) || minifiedMarkupPattern.test(file) || hasMinifiedLine(text)) return true;
  const header = text.slice(0, generatedHeaderLength);
  return generatedCommentPattern.test(header) || generatorMetaPattern.test(header);
}

interface SiblingTemplates {
  stylesByTemplate: ReadonlyMap<string, boolean>;
  incomplete: boolean;
}

// Sibling scripts are read once per folder: a folder of many pages would otherwise read every script for every page.
const templateUrlsByDirectory = new AsyncLocalStorage<Map<string, SiblingTemplates>>();

export function withTemplateUrlCache<Result>(scan: () => Result): Result {
  return templateUrlsByDirectory.run(new Map(), scan);
}

function siblingTemplateUrls(directory: string): SiblingTemplates {
  const cache = templateUrlsByDirectory.getStore();
  const known = cache?.get(directory);
  if (known) return known;
  const stylesByTemplate = new Map<string, boolean>();
  let scripts: string[];
  try {
    scripts = fs.readdirSync(directory).filter((name) => name.endsWith('.ts') && !name.endsWith('.d.ts'));
  } catch {
    const metadata = { stylesByTemplate, incomplete: true };
    cache?.set(directory, metadata);
    return metadata;
  }
  let incomplete = scripts.length > maxSiblingScriptCount;
  for (const name of scripts.slice(0, maxSiblingScriptCount)) {
    try {
      const source = readBoundedSource(path.join(directory, name), 'Angular component');
      collectTemplateUrls(name, source, stylesByTemplate);
    } catch {
      // A missing or oversized script must not prevent discovery in the remaining siblings.
      incomplete = true;
    }
  }
  const metadata = { stylesByTemplate, incomplete };
  cache?.set(directory, metadata);
  return metadata;
}

/** True for a template an Angular component loads: named `*.component.html` or named by a sibling script's templateUrl. */
function isAngularTemplate(file: string): boolean {
  if (angularComponentTemplatePattern.test(file)) return true;
  const resolved = path.resolve(file);
  return siblingTemplateUrls(path.dirname(resolved)).stylesByTemplate.has(path.basename(resolved));
}

/** Offset just after the `>` ending the tag opened at `tagStart`, skipping quoted attribute values; -1 if unterminated. */
export function openingTagEnd(text: string, tagStart: number): number {
  let quote = '';
  for (let index = tagStart; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === quote) quote = '';
    } else if (character === '"' || character === "'") quote = character;
    else if (character === '>') return index + 1;
  }
  return -1;
}

function skipBlock(text: string, name: string, from: number): number {
  const closing = new RegExp(`</${name}\\s*>`, 'ig');
  closing.lastIndex = from;
  const match = closing.exec(text);
  return match ? match.index + match[0].length : -1;
}

class UnsupportedVuePreprocessorError extends Error {
  constructor(language: string) {
    super(`Vue template uses unsupported preprocessor lang=${JSON.stringify(language)}`);
    this.name = 'UnsupportedVuePreprocessorError';
  }
}

class UnterminatedVueComponentError extends Error {
  constructor(construct: 'opening tag' | 'comment' | 'top-level block') {
    super(`Vue template discovery stopped at an unterminated ${construct}.`);
    this.name = 'UnterminatedVueComponentError';
  }
}

/** The value of the exact `lang` attribute of an opening tag; ignores `data-lang` and text inside other quoted values. */
function langAttribute(openingTag: string): string | undefined {
  const attributePattern = /([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
  for (const match of openingTag.slice(1).matchAll(attributePattern)) {
    if (match[1].toLowerCase() === 'lang') return match[2] ?? match[3] ?? match[4];
  }
  return undefined;
}

/** The content of the top-level `<template>` block of a .vue file; undefined when absent. Throws on unsupported `lang`. */
function vueTemplateStart(text: string, reportMalformed = false): number | undefined {
  let index = 0;
  while (index < text.length) {
    const tagStart = text.indexOf('<', index);
    if (tagStart === -1) return undefined;
    if (text.startsWith('<!--', tagStart)) {
      const commentEnd = htmlCommentEnd(text, tagStart);
      if (commentEnd !== -1) {
        index = commentEnd;
        continue;
      }
      if (reportMalformed) throw new UnterminatedVueComponentError('comment');
      return undefined;
    }
    const name = openingTagStartPattern.exec(text.slice(tagStart, tagStart + 64))?.[1];
    const tagEnd = name ? openingTagEnd(text, tagStart) : -1;
    if (!name || tagEnd === -1) {
      if (name && reportMalformed) throw new UnterminatedVueComponentError('opening tag');
      index = tagStart + 1;
      continue;
    }
    if (name.toLowerCase() === 'template') {
      const language = langAttribute(text.slice(tagStart, tagEnd));
      if (language && language.toLowerCase() !== 'html') throw new UnsupportedVuePreprocessorError(language);
      return tagStart;
    }
    if (text[tagEnd - 2] === '/') {
      index = tagEnd;
      continue;
    }
    const blockEnd = skipBlock(text, name, tagEnd);
    if (blockEnd === -1) {
      if (reportMalformed) throw new UnterminatedVueComponentError('top-level block');
      return undefined;
    }
    index = blockEnd;
  }
  return undefined;
}

function readVueTemplate(
  file: string,
  text: string,
  options?: boolean | TemplateObservers,
): MarkupDocument | undefined {
  const reportMalformed = typeof options === 'boolean' ? options : false;
  const observers = typeof options === 'object' ? options : undefined;
  const start = vueTemplateStart(text, reportMalformed);
  return start === undefined ? undefined : vueBlockDocument(file, text, start, observers);
}

export function markupDocument(file: string, text: string, observers?: TemplateObservers): MarkupDocument | undefined {
  const extension = path.extname(file).toLowerCase();
  if (extension === '.svelte') return templateDocument(file, text, 'svelte', { observers });
  if (extension === '.vue') return readVueTemplate(file, text, observers);
  if (extension === '.html' || extension === '.htm') {
    const { stylesByTemplate, incomplete } = siblingTemplateUrls(path.dirname(path.resolve(file)));
    const styles = stylesByTemplate.get(path.basename(file));
    const angular = styles !== undefined || angularComponentTemplatePattern.test(file);
    const document = templateDocument(file, text, angular ? 'angular' : 'html');
    // An uninspected component may also use this template and override normal inline hiding.
    if (angular) document.componentStyles = incomplete || styles;
    return document;
  }
  return undefined;
}

interface MarkupReview {
  line: number;
  ruleId: string;
  reason: string;
  standalone: boolean;
}

function withReviewedReasons(text: string, findings: Finding[]): Finding[] {
  if (!findings.length || !reviewMarkers.some((marker) => text.includes(marker))) return findings;
  const lines = text.split(/\r?\n/);
  const comments = new Map<number, MarkupReview | null>();
  const reportedIdRefReviews = new Set<number>();

  function reviewAt(line: number): MarkupReview | null {
    const cached = comments.get(line);
    if (cached !== undefined) return cached;
    const source = lines[line - 1] ?? '';
    const match = reviewCommentPattern.exec(source);
    const review = match
      ? { line, ruleId: match[1], reason: match[2], standalone: source.trimStart().startsWith('<!--') }
      : null;
    comments.set(line, review);
    return review;
  }

  return findings.map((finding) => {
    const line = finding.line ?? 1;
    const above = reviewAt(line - 1);
    const review = [reviewAt(line), above?.standalone ? above : null].find((entry) => entry?.ruleId === finding.ruleId);
    if (!review) return finding;
    const isIdRef = finding.ruleId === 'a11y-invalid-id-reference';
    const repeated = isIdRef && reportedIdRefReviews.has(review.line);
    if (isIdRef) reportedIdRefReviews.add(review.line);
    const contextualReason = repeated
      ? `Reviewed in source at line ${review.line}.`
      : `Reviewed in source: ${review.reason}`;
    return { ...finding, contextualReason };
  });
}

function analyzeTemplateFile(
  file: string,
  text: string,
  parsed?: MarkupDocument,
): { findings: Finding[]; skipReason?: string } {
  try {
    // Checked before the markup filter so an unsupported template is reported even in a file the filter would drop.
    const readVue = !parsed && path.extname(file).toLowerCase() === '.vue';
    const vueStart = readVue ? vueTemplateStart(text) : undefined;
    if (readVue && vueStart === undefined) return { findings: [] };
    if (isSkippedMarkup(file, text)) return { findings: [] };
    if (jinjaHtmlFile.test(file)) {
      const markup = maskJinja(text);
      if (markup === undefined) return { findings: [], skipReason: 'unsupported or unclosed Jinja directive' };
      const document = { ...templateDocument(file, markup, 'html'), text };
      return { findings: withReviewedReasons(text, checkMarkup(document)) };
    }
    if (path.extname(file).toLowerCase() === '.astro') {
      const astro = astroDocument(file, text);
      return astro
        ? { findings: withReviewedReasons(text, checkMarkup(astro)) }
        : { findings: [], skipReason: 'Astro compiler could not parse the static template' };
    }
    const document =
      parsed ?? (vueStart === undefined ? markupDocument(file, text) : vueBlockDocument(file, text, vueStart));
    if (!document) return { findings: [] };
    const findings = checkMarkup(document);
    for (const finding of competingAutofocusFindings(document)) findings.push(finding);
    return { findings: withReviewedReasons(text, findings) };
  } catch (error) {
    if (
      error instanceof UnsupportedVuePreprocessorError ||
      error instanceof TemplateBraceBudgetError ||
      error instanceof TemplateNestingLimitError
    ) {
      return { findings: [], skipReason: error.message };
    }
    throw error;
  }
}

export function hasRawHtmlToken(file: string, text: string): boolean {
  return file.toLowerCase().endsWith('.svelte') ? /\{\s*@html\b/.test(text) : text.includes('v-html');
}

function readComponentBindings(
  file: string,
  text: string,
): { bindings: RawHtmlBinding[]; scripts: string[]; skipReason?: string } {
  const bindings: RawHtmlBinding[] = [];
  const scripts: string[] = [];
  const isSvelte = file.toLowerCase().endsWith('.svelte');
  const rawHtml = (binding: RawHtmlBinding) => bindings.push(binding);
  const script = (source: string, attributes: readonly MarkupAttribute[]) => {
    if (isSvelte) {
      if (attributes.some(({ name }) => name === 'module' || name === 'context')) return;
    } else if (!attributes.some(({ name, value }) => name === 'setup' && value.kind === 'static')) {
      return;
    }
    scripts.push(source);
  };
  try {
    if (isSkippedMarkup(file, text)) return { bindings, scripts };
    // Unsupported dialects cannot be ruled out with a native-template token prefilter.
    const vueStart = isSvelte ? undefined : vueTemplateStart(text, true);
    if (!hasRawHtmlToken(file, text)) return { bindings, scripts };
    if (isSvelte) {
      templateDocument(file, text, 'svelte', { observers: { rawHtml, script } });
    } else if (vueStart !== undefined) {
      vueBlockDocument(file, text, vueStart, { rawHtml });
      if (bindings.length) templateDocument(file, text, 'vue', { observers: { script } });
    }
    return { bindings, scripts };
  } catch (error) {
    if (
      error instanceof UnsupportedVuePreprocessorError ||
      error instanceof UnterminatedVueComponentError ||
      error instanceof TemplateBraceBudgetError ||
      error instanceof TemplateNestingLimitError
    )
      return { bindings: [], scripts: [], skipReason: error.message };
    throw error;
  }
}

export { analyzeTemplateFile, isAngularTemplate, readComponentBindings, readVueTemplate, withReviewedReasons };
