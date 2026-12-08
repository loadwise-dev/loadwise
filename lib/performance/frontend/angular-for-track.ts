// angular-track-by-index: `@for (item of items; track $index) { <input [(ngModel)]="item.name"> }`. Tracking by
// position makes Angular reuse each row's view for whatever item now sits there, so form input, bound values and leave
// animations stay with the position. Reported only when the rows hold such state and the list is not fixed.
import { openingTagEnd } from '../../accessibility/template-file.js';
import { HTML_COMMENT, metadataProperty, stringValueOf } from './frontend-render-perf.js';
import type { ExternalTemplate } from './frontend-render-perf.js';
import { closingBracket, isFixedList, isUnusedAlias, splitTopLevel } from './list-identity.js';
import type { ObjectLiteralExpression, PropertyAssignment } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const FOR_BLOCK = /(?<![\w$@.])@for\s*\(/g;
const LOOP_SOURCE = /^\s*([$A-Z_a-z][$\w]*)\s+of\s+([\s\S]+)$/;
const TRACK_CLAUSE = /^track\s+([\s\S]+)$/;
const LET_ALIAS = /^([$A-Z_a-z][$\w]*)\s*=\s*\$index$/;
// Native form controls, `[(ngModel)]` or reactive-form bindings on any element or component, and `[@fade]` or `@fade`
// animation triggers.
const STATEFUL_ROW =
  /<(?:input|select|textarea)(?=[\s/>])|\[\(ngModel\)\]|\bformControlName\b|\[formControl\]|<[a-z][^>]*\s\[?@[A-Za-z]/i;

// The `track $index` loops of a template, as the header text written between the parentheses.
function indexTrackedLoops(template: string): string[] {
  const text = template.replaceAll(HTML_COMMENT, '');
  const loops: string[] = [];
  for (const match of text.matchAll(FOR_BLOCK)) {
    const open = match.index + match[0].length - 1;
    const headerEnd = closingBracket(text, open);
    const bodyOpen = headerEnd === -1 ? -1 : text.slice(headerEnd).search(/\S/) + headerEnd;
    if (bodyOpen < headerEnd || text[bodyOpen] !== '{') continue;
    const bodyEnd = closingBlockBrace(text, bodyOpen);
    const header = text.slice(open + 1, headerEnd - 1);
    if (bodyEnd !== -1 && tracksIndex(header) && STATEFUL_ROW.test(text.slice(bodyOpen + 1, bodyEnd - 1)))
      loops.push(header.trim());
  }
  return loops;
}

// Quotes in markup text are ordinary characters. Interpolations and tag attributes own their delimiters.
function closingBlockBrace(text: string, open: number): number {
  let depth = 1;
  for (let index = open + 1; index < text.length; index++) {
    if (text.startsWith('{{', index) || (text[index] === '<' && /^<\/?[a-z]/i.test(text.slice(index, index + 3)))) {
      const end = text[index] === '{' ? closingBracket(text, index) : openingTagEnd(text, index);
      if (end === -1) return -1;
      index = end - 1;
      continue;
    }
    if (text[index] === '{') depth++;
    else if (text[index] === '}' && --depth === 0) return index + 1;
  }
  return -1;
}

function tracksIndex(header: string): boolean {
  const [loop, ...clauses] = splitTopLevel(header, ';') ?? [];
  const [, item, source] = (loop && LOOP_SOURCE.exec(loop)) || [];
  if (!item || !source || isUnusedAlias(item) || isFixedList(source)) return false;
  const indexAliases = new Set(['$index']);
  for (const clause of clauses) {
    if (!clause.startsWith('let ')) continue;
    for (const alias of splitTopLevel(clause.slice(4)) ?? []) {
      const name = LET_ALIAS.exec(alias)?.[1];
      if (name) indexAliases.add(name);
    }
  }
  return clauses.some((clause) => indexAliases.has(TRACK_CLAUSE.exec(clause)?.[1].trim() ?? ''));
}

function reportIndexTracking(property: PropertyAssignment, loops: string[], context: PerformanceRuleContext, url = '') {
  const more = loops.length > 1 ? ` (and ${loops.length - 1} more in this template)` : '';
  const location = url ? ` in \`${url}\`` : '';
  const loop = loops[0].replaceAll(/\p{Cc}/gu, ' ');
  context.report(
    property,
    'angular-track-by-index',
    `\`@for (${loop})\`${location}${more} tracks rows by position, so when items are inserted, removed or reordered Angular reuses each row's view for a different item: form input, bound values and animations stay with the position instead of the item. Track a stable identifier such as \`track item.id\`.`,
  );
}

function checkForTrackIndex(
  metadata: ObjectLiteralExpression,
  template: ExternalTemplate | undefined,
  context: PerformanceRuleContext,
) {
  const inline = metadataProperty(metadata, 'template');
  const inlineText = inline && stringValueOf(inline.initializer);
  const inlineLoops = inlineText ? indexTrackedLoops(inlineText) : [];
  if (inline && inlineLoops.length) reportIndexTracking(inline, inlineLoops, context);
  const external = metadataProperty(metadata, 'templateUrl');
  const externalLoops = external && template ? indexTrackedLoops(template.text) : [];
  if (external && template && externalLoops.length) reportIndexTracking(external, externalLoops, context, template.url);
}

export { checkForTrackIndex };
