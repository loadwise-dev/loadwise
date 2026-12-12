// angular-track-by-index: `@for (item of items; track $index) { <input [(ngModel)]="item.name"> }`. Tracking by
// position makes Angular reuse each row's view for whatever item now sits there, so form input, bound values and leave
// animations stay with the position. Reported only when the rows hold such state and the list is not fixed.
import { openingTagEnd } from '../../accessibility/template-file.js';
import { HTML_COMMENT, metadataProperty, stringValueOf } from './frontend-render-perf.js';
import type { ExternalTemplate } from './frontend-render-perf.js';
import { closingBracket, isFixedList, isFormControl, isUnusedAlias, splitTopLevel } from './list-identity.js';
import type { ObjectLiteralExpression, PropertyAssignment } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const BLOCK_HEADER = /(?<![\w$@.])@(for|if|else\s+if|switch|case|defer|placeholder|loading)\s*\(/y;
const BLOCK_BRACE = /\s*\{/y;
const TAG_NAME = /<(\/?)([a-z][^\s/>]*)/iy;
const ATTRIBUTE = /\s+([^\s=/>]+)(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?/y;
const LOOP_SOURCE = /^([$A-Z_a-z][$\w]*)\s+of\s+(\S[\s\S]*)$/;
const TRACK_CLAUSE = /^track\s+([$A-Z_a-z][$\w]*)$/;
const LET_ALIAS = /^([$A-Z_a-z][$\w]*)\s*=\s*\$index$/;
const STATEFUL_ATTRIBUTE =
  /^(?:\[\(ngModel\)\]|formControlName|\[formControl(?:Name)?\]|@[a-z][\w$-]*|\[@[a-z][\w$-]*\])$/i;
const CONTROL_CHARACTERS = /\p{Cc}/gu;

function hasStatefulAttribute(text: string, start: number, end: number): boolean {
  ATTRIBUTE.lastIndex = start;
  while (ATTRIBUTE.lastIndex < end) {
    const name = ATTRIBUTE.exec(text)?.[1];
    if (!name) return false;
    if (STATEFUL_ATTRIBUTE.test(name)) return true;
  }
  return false;
}

function statefulTag(text: string, tag: RegExpExecArray, start: number, end: number): boolean {
  return !tag[1] && (isFormControl(tag[2].toLowerCase()) || hasStatefulAttribute(text, start, end));
}

function blockAt(text: string, index: number): { end: number; opensBody: boolean; trackedHeader?: string } | undefined {
  BLOCK_HEADER.lastIndex = index;
  const block = BLOCK_HEADER.exec(text)?.[1];
  if (!block) return;
  const open = BLOCK_HEADER.lastIndex - 1;
  const headerEnd = closingBracket(text, open);
  if (headerEnd === -1) return { end: -1, opensBody: false };
  BLOCK_BRACE.lastIndex = headerEnd;
  if (!BLOCK_BRACE.test(text)) return { end: headerEnd, opensBody: false };
  const end = BLOCK_BRACE.lastIndex;
  if (block !== 'for') return { end, opensBody: true };
  const header = text.slice(open + 1, headerEnd - 1);
  return { end, opensBody: true, trackedHeader: tracksIndex(header) ? header.trim() : undefined };
}

// The `track $index` loops of a template, as the header text written between the parentheses.
function indexTrackedLoops(template: string): string[] {
  const text = template.replaceAll(HTML_COMMENT, '');
  const loops: { header: string; stateful: boolean }[] = [];
  const openLoops = new Map<number, { loop: (typeof loops)[number]; statefulTags: number }>();
  let depth = 0;
  let statefulTags = 0;
  // Count actual opening tags in one pass, including within nested loop bodies, without interpreting attribute values
  // or interpolations as markup.
  let cursor = 0;
  while (cursor < text.length) {
    const index = cursor;
    cursor++;
    const character = text[index];
    if (text.startsWith('{{', index)) {
      const end = closingBracket(text, index);
      if (end === -1) break;
      cursor = end;
      continue;
    }
    if (character === '<') {
      TAG_NAME.lastIndex = index;
      const tag = TAG_NAME.exec(text);
      if (!tag) continue;
      const end = openingTagEnd(text, TAG_NAME.lastIndex);
      if (end === -1) break;
      statefulTags += Number(statefulTag(text, tag, TAG_NAME.lastIndex, end));
      cursor = end;
      continue;
    }
    if (character === '@') {
      const block = blockAt(text, index);
      if (!block) continue;
      if (block.end === -1) break;
      cursor = block.end;
      depth += Number(block.opensBody);
      if (!block.trackedHeader) continue;
      const loop = { header: block.trackedHeader, stateful: false };
      loops.push(loop);
      openLoops.set(depth, { loop, statefulTags });
      continue;
    }
    if (character === '{') depth++;
    else if (character === '}' && depth > 0) {
      const entry = openLoops.get(depth);
      if (entry) {
        entry.loop.stateful = statefulTags > entry.statefulTags;
        openLoops.delete(depth);
      }
      depth--;
    }
  }
  return loops.filter(({ stateful }) => stateful).map(({ header }) => header);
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
  return clauses.some((clause) => indexAliases.has(TRACK_CLAUSE.exec(clause)?.[1] ?? ''));
}

function reportIndexTracking(property: PropertyAssignment, loops: string[], context: PerformanceRuleContext, url = '') {
  const more = loops.length > 1 ? ` (and ${loops.length - 1} more in this template)` : '';
  const location = url ? ` in \`${url.replaceAll(CONTROL_CHARACTERS, ' ')}\`` : '';
  const loop = loops[0].replaceAll(CONTROL_CHARACTERS, ' ');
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
