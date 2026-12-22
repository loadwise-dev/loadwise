// Reads the attributes of one start tag, and the template statements that can stand among them, into the element
// model: plain attributes, spreads, conditional directives and the names a binding element introduces.
import { normalizeAttribute } from './template-attributes.js';
import type { TemplateDialect } from './template-attributes.js';
import type { MarkupAttribute } from './markup.js';
import { bindingNames, decodeVueExpression, vueScopeNames } from './template-binding-scope.js';
import type { ParsedAttributes } from './template-element-model.js';
import { isWhitespace } from './template-source.js';
import type { TemplateSource } from './template-source.js';
import { serverTagMarkers } from './template-tag-tables.js';

function endsAttributeName(text: string, index: number): boolean {
  const character = text[index];
  if (isWhitespace(character) || character === '=' || character === '>') return true;
  return character === '/' && text[index + 1] === '>';
}

class AttributeScanner {
  private readonly dialect: TemplateDialect;
  private readonly source: TemplateSource;
  private readonly scanBrace: (open: number) => number;
  private readonly collectRawHtml: boolean;
  private readonly collectVueLoops: boolean;
  private readonly onAttribute?: (name: string, start: number, end: number, tagName?: string) => void;
  private readonly onSvelteUndefinedClick?: (attribute: MarkupAttribute) => void;

  constructor(
    dialect: TemplateDialect,
    source: TemplateSource,
    scanBrace: (open: number) => number,
    collectRawHtml: boolean,
    collectVueLoops: boolean,
    onAttribute?: (name: string, start: number, end: number, tagName?: string) => void,
    onSvelteUndefinedClick?: (attribute: MarkupAttribute) => void,
  ) {
    this.dialect = dialect;
    this.source = source;
    this.scanBrace = scanBrace;
    this.collectRawHtml = collectRawHtml;
    this.collectVueLoops = collectVueLoops;
    this.onAttribute = onAttribute;
    this.onSvelteUndefinedClick = onSvelteUndefinedClick;
  }

  /** Reads the attributes from `from` to the end of the tag, or to the region end when the tag never closes. */
  parse(from: number, tagName?: string): ParsedAttributes {
    const parsed: ParsedAttributes = {
      attributes: [],
      hasSpreadAttributes: false,
      isConditional: false,
      isSelfClosing: false,
      next: this.source.end,
    };
    let index = from;
    while (index < this.source.end) {
      const character = this.source.text[index];
      if (isWhitespace(character)) index++;
      else if (character === '>') return { ...parsed, next: index + 1 };
      else if (character === '/' && this.source.text[index + 1] === '>')
        return { ...parsed, isSelfClosing: true, next: index + 2 };
      else if (character === '/') index++;
      else index = this.readAttribute(index, parsed, tagName);
    }
    return parsed;
  }

  /** Reads one attribute (or template statement inside the tag) at `index` into `parsed`; returns the next offset. */
  private readAttribute(index: number, parsed: ParsedAttributes, tagName?: string): number {
    const serverEnd = this.skipServerMarkerInTag(index);
    if (serverEnd !== -1) {
      parsed.hasSpreadAttributes = true;
      return serverEnd;
    }
    if (this.dialect === 'svelte' && this.source.text[index] === '{')
      return this.readSvelteTagBrace(index, parsed, tagName);
    const { rawName, nameEnd } = this.readAttributeName(index);
    if (nameEnd === index) return index + 1;
    if (this.dialect === 'vue' && rawName === 'v-pre') parsed.vuePre = true;
    const { value, isBraced, next } = this.readAttributeValue(nameEnd);
    this.onAttribute?.(rawName, index, next, tagName);
    this.recordScopeNames(parsed, index, rawName, value);
    this.record(parsed, index, normalizeAttribute(this.dialect, rawName, value, isBraced));
    return next;
  }

  private readAttributeName(index: number): { rawName: string; nameEnd: number } {
    let nameEnd = index;
    while (nameEnd < this.source.end && !endsAttributeName(this.source.text, nameEnd)) nameEnd++;
    return { rawName: this.source.text.slice(index, nameEnd), nameEnd };
  }

  // Vue directives and Svelte `let:` declarations bind names the element's subtree can use.
  private recordScopeNames(parsed: ParsedAttributes, index: number, rawName: string, value: string | undefined): void {
    if (this.dialect === 'vue') {
      if (rawName === 'v-for' && this.collectVueLoops) parsed.vueLoop = true;
      if (rawName === 'v-html' && value && this.collectRawHtml) {
        (parsed.rawHtml ??= []).push({ expression: decodeVueExpression(value), offset: index });
      } else {
        const names = vueScopeNames(rawName, value);
        if (names.length) (parsed.scopedNames ??= []).push(...names);
      }
    } else if (this.dialect === 'svelte' && rawName.startsWith('let:')) {
      (parsed.scopedNames ??= []).push(...bindingNames(value ?? rawName.slice(4)));
    }
  }

  private skipServerMarkerInTag(index: number): number {
    if (this.dialect !== 'html') return -1;
    for (const [opener, closer] of serverTagMarkers) {
      if (!this.source.text.startsWith(opener, index)) continue;
      const close = this.source.indexWithin(closer, index + opener.length);
      return close === -1 ? this.source.end : close + closer.length;
    }
    return -1;
  }

  private readSvelteTagBrace(index: number, parsed: ParsedAttributes, tagName?: string): number {
    const close = this.scanBrace(index);
    if (close === -1) return this.source.end;
    const inner = this.source.text.slice(index + 1, close - 1).trim();
    if (inner.startsWith('...')) {
      parsed.hasSpreadAttributes = true;
      this.onAttribute?.('...', index, close, tagName);
    } else if (/^@attach\s/.test(inner)) {
      this.record(parsed, index, { kind: 'attribute', name: '@attach', value: { kind: 'dynamic' } });
    } else if (/^[\w$]+$/.test(inner)) {
      this.onAttribute?.(inner, index, close, tagName);
      this.record(parsed, index, { kind: 'attribute', name: inner.toLowerCase(), value: { kind: 'dynamic' } });
    }
    return close;
  }

  private quotedValueEnd(start: number, quote: string): number {
    if (this.dialect !== 'svelte') {
      const close = this.source.indexWithin(quote, start);
      return close === -1 ? this.source.end : close;
    }
    let cursor = start;
    while (cursor < this.source.end && this.source.text[cursor] !== quote) {
      if (this.source.text[cursor] === '{') {
        cursor = this.scanBrace(cursor);
        if (cursor === -1) return this.source.end;
      } else cursor++;
    }
    return cursor;
  }

  private readAttributeValue(afterName: number): { value: string | undefined; isBraced: boolean; next: number } {
    let index = afterName;
    while (isWhitespace(this.source.text[index])) index++;
    if (this.source.text[index] !== '=') return { value: undefined, isBraced: false, next: afterName };
    index++;
    while (isWhitespace(this.source.text[index])) index++;
    const opener = this.source.text[index];
    if (opener === '"' || opener === "'") {
      const valueEnd = this.quotedValueEnd(index + 1, opener);
      return {
        value: this.source.text.slice(index + 1, valueEnd),
        isBraced: false,
        next: Math.min(valueEnd + 1, this.source.end),
      };
    }
    if (opener === '{' && this.dialect === 'svelte') {
      const close = this.scanBrace(index);
      const valueEnd = close === -1 ? this.source.end : close;
      return {
        value: this.source.text.slice(index + 1, close === -1 ? valueEnd : close - 1),
        isBraced: true,
        next: valueEnd,
      };
    }
    let valueEnd = index;
    while (
      valueEnd < this.source.end &&
      !isWhitespace(this.source.text[valueEnd]) &&
      this.source.text[valueEnd] !== '>'
    )
      valueEnd++;
    // In HTML a slash immediately following an unquoted value is part of that value.
    const closesTag =
      this.dialect !== 'html' &&
      this.source.text[valueEnd] === '>' &&
      this.source.text[valueEnd - 1] === '/' &&
      valueEnd - 1 > index;
    return {
      value: this.source.text.slice(index, closesTag ? valueEnd - 1 : valueEnd),
      isBraced: false,
      next: closesTag ? valueEnd - 1 : valueEnd,
    };
  }

  private record(
    parsed: ParsedAttributes,
    nameOffset: number,
    normalized: ReturnType<typeof normalizeAttribute>,
  ): void {
    if (normalized.kind === 'spread') parsed.hasSpreadAttributes = true;
    else if (normalized.kind === 'conditional') {
      parsed.isConditional = true;
      if (normalized.externalThen) parsed.externalThen = true;
      if (normalized.visibilityDirective) {
        const position = this.source.lineAndColumn(nameOffset);
        parsed.attributes.push({ name: normalized.visibilityDirective, value: { kind: 'dynamic' }, ...position });
      }
    } else if (normalized.kind === 'attribute' || normalized.kind === 'svelte-undefined-click') {
      const { line, column } = this.source.lineAndColumn(nameOffset);
      const attribute: MarkupAttribute =
        normalized.kind === 'attribute'
          ? {
              name: normalized.name,
              value: normalized.value,
              ...(normalized.nonActivating && { nonActivating: true }),
              ...(normalized.capturePhase && { capturePhase: true }),
              ...(normalized.preventsDefault && { preventsDefault: true }),
              ...(normalized.twoWayBinding && { twoWayBinding: true }),
              line,
              column,
            }
          : { name: 'onclick', value: { kind: 'dynamic' }, line, column };
      parsed.attributes.push(attribute);
      if (normalized.kind === 'svelte-undefined-click') this.onSvelteUndefinedClick?.(attribute);
    }
  }
}

export { AttributeScanner };
