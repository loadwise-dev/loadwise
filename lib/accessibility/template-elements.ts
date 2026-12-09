// Reads HTML files and Vue, Svelte and Angular templates into the element model with a tolerant tokenizer: it never
// throws, ignores end tags that match nothing and closes elements left open at the end of the region.
import { intrinsicTagPattern } from './markup.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';
import { TemplateBraceBudgetError, svelteBraceEnd } from './template-braces.js';
import { normalizeAttribute } from './template-attributes.js';
import type { TemplateDialect } from './template-attributes.js';
import { bindingNames, decodeVueExpression, svelteScopeNames, vueScopeNames } from './template-binding-scope.js';
import {
  buttonScopeBoundaries,
  foreignContentRoots,
  impliedClosures,
  rawTextElements,
  serverTagMarkers,
  voidElements,
} from './template-tag-tables.js';

// Integration points are namespace-specific: SVG's mtext is not a MathML text integration point.
const htmlIntegrationPointsByRoot: Readonly<Record<string, ReadonlySet<string>>> = {
  svg: new Set(['foreignobject']),
  math: new Set(['mi', 'mo', 'mn', 'ms', 'mtext']),
};

export type { TemplateDialect };

const linkTextClosingTag = /([^<{}]*)<\/a(?=[\s>])/iy;
const captionTextClosingTag = /([^<{}]*)<\/caption(?=[\s>])/iy;
// Rules and the tree walks recurse once per nesting level; deeper tags of a pathological file become siblings so the
// recursion stays shallow.
const maxOpenElements = 500;
// Buttons, and the icon elements whose emptiness decides a button's name.
const textTrackedTags: ReadonlySet<string> = new Set(['button', 'i', 'span']);
const maxBracePasses = 4;

class TemplateNestingLimitError extends Error {
  constructor() {
    super('Raw HTML template analysis exceeded its element nesting limit.');
  }
}

interface OpenElement {
  tagName: string;
  matchKey: string;
  isIntrinsic: boolean;
  isTransparent: boolean;
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  vuePre?: boolean;
  vueLiteral: boolean;
  scopedNames: Set<string>;
  templateScopes?: ReadonlySet<string>;
  staticText?: string;
  hasPossibleDirectText?: true;
  children: MarkupElement[];
  line: number;
  column: number;
}

interface OpenElementInit {
  tagName: string;
  matchKey: string;
  offset: number;
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  isTransparent: boolean;
  vueLiteral?: boolean;
  scopedNames?: string[];
}

interface ParsedAttributes {
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  isSelfClosing: boolean;
  vuePre?: boolean;
  next: number;
  scopedNames?: string[];
  rawHtml?: { expression: string | undefined; offset: number }[];
}

export interface RawHtmlBinding {
  expression: string | undefined;
  line: number;
  column: number;
  scopes: readonly ReadonlySet<string>[];
}

interface TemplateObservers {
  rawHtml?: (binding: RawHtmlBinding) => void;
  script?: (source: string, attributes: readonly MarkupAttribute[]) => void;
}

function lineStartOffsets(text: string): number[] {
  return [0, ...Array.from(text.matchAll(/\n/g), (newline) => newline.index + 1)];
}

function isPossibleButtonText(text: string, position: number, constructEnd: number): boolean {
  const character = text[position];
  return (
    (constructEnd === -1 && !isWhitespace(character)) ||
    character === '{' ||
    text.startsWith('<![CDATA[', position) ||
    text.startsWith('<%', position) ||
    text.startsWith('<?', position)
  );
}

function isTransparentTag(tagName: string, dialect: TemplateDialect): boolean {
  if (tagName === 'template') return dialect === 'vue' || dialect === 'angular';
  return tagName === 'ng-template' || tagName === 'ng-container' || tagName === 'svelte:fragment';
}

function isWhitespace(character: string | undefined): boolean {
  return character === ' ' || character === '\n' || character === '\t' || character === '\r' || character === '\f';
}

function selfClosesTag(
  dialect: TemplateDialect,
  stack: readonly OpenElement[],
  tagName: string,
  isSelfClosing: boolean,
): boolean {
  if (!isSelfClosing) return false;
  // Standalone HTML ignores the slash on non-void elements. Keep existing foreign and template boundaries.
  if (dialect !== 'html' || foreignContentRoots.has(tagName)) return true;
  // foreignObject and MathML text integration points parse their content as HTML, so the slash is ignored.
  const rootIndex = stack.findLastIndex((ancestor) => foreignContentRoots.has(ancestor.tagName));
  if (rootIndex < 0) return false;
  const integrationPoints = htmlIntegrationPointsByRoot[stack[rootIndex].tagName];
  return !stack.slice(rootIndex + 1).some((ancestor) => integrationPoints?.has(ancestor.tagName));
}

function endsAttributeName(text: string, index: number): boolean {
  const character = text[index];
  if (isWhitespace(character) || character === '=' || character === '>') return true;
  return character === '/' && text[index + 1] === '>';
}

const rawTextClosers = ['</script', '</style', '</textarea', '</title'];

type PositionAt = (offset: number) => { line: number; column: number };

class TemplateParser {
  private position: number;
  private readonly lineStarts: number[];
  private readonly stack: OpenElement[];
  private readonly lastIndexByNeedle = new Map<string, number>();
  private readonly svelteScopes: { block: string; names: Set<string>; elementDepth: number }[] = [];
  private readonly svelteRootNames = new Set<string>();
  private ambientScopeSnapshot: ReadonlySet<string> | undefined | null = undefined;
  private svelteConditionalDepth = 0;
  private overflowSvelteScopeDepth = 0;
  private braceWorkLeft: number;

  constructor(
    private readonly text: string,
    private readonly dialect: TemplateDialect,
    start: number,
    private readonly end: number,
    private readonly sourcePosition?: PositionAt,
    private readonly observers?: TemplateObservers,
  ) {
    this.position = start;
    this.braceWorkLeft = (end - start) * maxBracePasses;
    this.lineStarts = sourcePosition ? [] : lineStartOffsets(text);
    this.stack = [
      this.openElement({
        tagName: '',
        matchKey: '',
        offset: 0,
        attributes: [],
        hasSpreadAttributes: false,
        isConditional: false,
        isTransparent: false,
      }),
    ];
  }

  parse(singleRoot = false): MarkupElement[] {
    while (this.position < this.end) {
      const element = this.top();
      const next = this.readConstruct(this.position, singleRoot && this.stack.length === 1);
      if (textTrackedTags.has(element.tagName) && isPossibleButtonText(this.text, this.position, next))
        element.hasPossibleDirectText = true;
      this.position = next === -1 ? this.position + 1 : next;
      if (singleRoot && this.stack.length === 1) break;
    }
    this.closeDownTo(1);
    return this.stack[0].children;
  }

  private top(): OpenElement {
    return this.stack[this.stack.length - 1];
  }

  private lineAndColumn(offset: number): { line: number; column: number } {
    if (this.sourcePosition) return this.sourcePosition(offset);
    let low = 0;
    let high = this.lineStarts.length - 1;
    while (low < high) {
      const middle = Math.ceil((low + high) / 2);
      if (this.lineStarts[middle] <= offset) low = middle;
      else high = middle - 1;
    }
    return { line: low + 1, column: offset - this.lineStarts[low] + 1 };
  }

  private openElement(init: OpenElementInit): OpenElement {
    const { tagName, matchKey, offset, attributes, hasSpreadAttributes, isConditional, isTransparent } = init;
    const { line, column } = this.lineAndColumn(offset);
    return {
      tagName,
      matchKey,
      isIntrinsic: intrinsicTagPattern.test(tagName),
      isTransparent,
      attributes,
      hasSpreadAttributes,
      isConditional,
      vueLiteral: init.vueLiteral ?? false,
      scopedNames: new Set(init.scopedNames),
      children: [],
      line,
      column,
    };
  }

  /** The end of the construct starting at `at`, or -1 when `at` is plain text. */
  private readConstruct(at: number, sfcWrapper: boolean): number {
    const character = this.text[at];
    if (character === '<') return this.readMarkup(at, sfcWrapper);
    if (character === '{') return this.readBrace(at);
    return -1;
  }

  private indexWithin(needle: string, from: number): number {
    // Once no `needle` remains past `from`, every later search for it is answered without scanning to the end again.
    let lastIndex = this.lastIndexByNeedle.get(needle);
    if (lastIndex === undefined) {
      lastIndex = this.text.lastIndexOf(needle);
      this.lastIndexByNeedle.set(needle, lastIndex);
    }
    if (from > lastIndex) return -1;
    const index = this.text.indexOf(needle, from);
    return index === -1 || index + needle.length > this.end ? -1 : index;
  }

  /** Consumes `at` up to just past `closer`, or to the region end when it never comes. */
  private skipUntil(closer: string, from: number): number {
    const close = this.indexWithin(closer, from);
    return close === -1 ? this.end : close + closer.length;
  }

  private readMarkup(at: number, sfcWrapper: boolean): number {
    const following = this.text[at + 1];
    const isServerHtml = this.dialect === 'html';
    if (isServerHtml && following === '%' && this.indexWithin('%>', at + 2) !== -1) return this.skipUntil('%>', at + 2);
    if (following === '?') return this.skipUntil(isServerHtml ? '?>' : '>', at + 2);
    if (this.text.startsWith('<!--', at)) return this.skipUntil('-->', at + 4);
    if (this.text.startsWith('<![CDATA[', at)) return this.skipUntil(']]>', at + 9);
    if (following === '!') return this.skipUntil('>', at + 2);
    if (isServerHtml && following === '/' && this.text[at + 2] === '{') return this.skipUntil('>', at + 3);
    if (isServerHtml && following === '{') return this.skipDynamicTag(at);
    if (following === '/' && /[A-Za-z]/.test(this.text[at + 2] ?? '')) return this.readEndTag(at);
    if (/[A-Za-z]/.test(following ?? '')) return this.readStartTag(at, sfcWrapper);
    return -1;
  }

  /**
   * Skips `<{...}>` and its uncertain body. The body ends at the dynamic closing tag that balances the opening one; without it,
   * at the first literal raw-text closer, because the dynamic name may be `script` or `style` and a `/` does not
   * self-close those.
   */
  private skipDynamicTag(at: number): number {
    const parsed = this.parseAttributes(at + 1);
    const closeStart = this.matchingDynamicCloser(parsed.next);
    if (closeStart !== -1) return this.skipUntil('>', closeStart + 3);
    if (parsed.isSelfClosing) return parsed.next;
    const rawTextCloser = rawTextClosers
      .map((closer) => this.indexWithin(closer, parsed.next))
      .filter((index) => index !== -1)
      .sort((first, second) => first - second)[0];
    return rawTextCloser === undefined ? parsed.next : this.skipUntil('>', rawTextCloser);
  }

  /** The `</{` that closes the dynamic tag opened just before `from`, stepping over balanced dynamic tags inside. */
  private matchingDynamicCloser(from: number): number {
    let depth = 1;
    for (let cursor = from; ;) {
      const opener = this.indexWithin('<{', cursor);
      const closer = this.indexWithin('</{', cursor);
      if (closer === -1) return -1;
      if (opener === -1 || closer < opener) {
        depth--;
        if (depth === 0) return closer;
        cursor = closer + 3;
        continue;
      }
      const nested = this.parseAttributes(opener + 1);
      if (!nested.isSelfClosing) depth++;
      cursor = nested.next;
    }
  }

  private readBrace(at: number): number {
    if (this.dialect === 'svelte') {
      const end = this.closingBrace(at);
      if (end !== -1) this.trackSvelteConditional(this.text.slice(at + 1, end - 1));
      if (end !== -1) this.observeSvelteBrace(at, this.text.slice(at + 1, end - 1));
      return end;
    }
    if (this.text[at + 1] === '#' && this.dialect === 'html') return this.skipUntil('#}', at + 2);
    if (this.text[at + 1] === '%' && this.dialect === 'html') {
      return this.indexWithin('%}', at + 2) === -1 ? -1 : this.skipUntil('%}', at + 2);
    }
    if (this.text[at + 1] !== '{' || this.indexWithin('}}', at + 2) === -1) return -1;
    return this.skipUntil('}}', at + 2);
  }

  // Markup inside {#if}, {#each}, {#await} or a {#snippet} declaration may not render, so elements there count as conditional.
  private trackSvelteConditional(content: string): void {
    const block = /^([#/])(if|each|await|snippet)\b/.exec(content);
    if (block?.[1] === '#') this.svelteConditionalDepth++;
    else if (block && this.svelteConditionalDepth > 0) this.svelteConditionalDepth--;
  }

  private observeSvelteBrace(at: number, content: string): void {
    const marker = /^([#:/@])(\w+)\s*([\s\S]*)$/.exec(content);
    if (!marker) return;
    const [, prefix, block, expression] = marker;
    if (prefix === '#') {
      if (this.svelteScopes.length >= maxOpenElements) {
        if (this.observers?.rawHtml) throw new TemplateBraceBudgetError();
        this.overflowSvelteScopeDepth++;
        return;
      }
      const names = new Set(svelteScopeNames(block, expression));
      this.svelteScopes.push({ block, names, elementDepth: this.stack.length });
      if (names.size > 0) this.ambientScopeSnapshot = null;
    } else if (prefix === '/') {
      if (this.overflowSvelteScopeDepth > 0) {
        this.overflowSvelteScopeDepth--;
        return;
      }
      if (this.svelteScopes.at(-1)?.block === block) {
        const popped = this.svelteScopes.pop();
        if (popped && popped.names.size > 0) this.ambientScopeSnapshot = null;
      }
    } else if (prefix === ':') {
      if (this.overflowSvelteScopeDepth > 0) return;
      const scope = this.svelteScopes.at(-1);
      if (scope) {
        const hadNames = scope.names.size > 0;
        scope.names = new Set(svelteScopeNames(block, expression));
        if (hadNames || scope.names.size > 0) this.ambientScopeSnapshot = null;
      }
    } else if (block === 'const') {
      const blockScope = this.overflowSvelteScopeDepth === 0 ? this.svelteScopes.at(-1) : undefined;
      const localScope = this.stack.length > 1 ? this.top().scopedNames : this.svelteRootNames;
      const names = blockScope?.elementDepth === this.stack.length ? blockScope.names : localScope;
      const previousSize = names.size;
      for (const name of bindingNames(expression)) names.add(name);
      if (names.size !== previousSize) this.ambientScopeSnapshot = null;
    } else if (block === 'html' && expression) {
      this.observers?.rawHtml?.({
        expression,
        ...this.lineAndColumn(at),
        scopes: [
          this.svelteRootNames,
          ...this.stack.map((frame) => frame.scopedNames),
          ...this.svelteScopes.map((scope) => scope.names),
        ],
      });
    }
  }

  /** The offset just after a Svelte interpolation, or -1 if its closing brace is missing. */
  private closingBrace(open: number): number {
    if (this.indexWithin('}', open) === -1) return -1;
    const consume = (work: number) => {
      this.braceWorkLeft -= work;
      if (this.braceWorkLeft < 0) throw new TemplateBraceBudgetError();
    };
    const close = svelteBraceEnd(this.text, open, this.end, consume);
    return close === -1 ? -1 : close + 1;
  }

  private readEndTag(at: number): number {
    let nameEnd = at + 2;
    while (nameEnd < this.end && !isWhitespace(this.text[nameEnd]) && !'/>'.includes(this.text[nameEnd])) nameEnd++;
    const rawName = this.text.slice(at + 2, nameEnd);
    const matchKey = this.dialect === 'html' ? rawName.toLowerCase() : rawName;
    const close = this.indexWithin('>', nameEnd);
    for (let index = this.stack.length - 1; index > 0; index--) {
      if (this.stack[index].matchKey !== matchKey) continue;
      this.closeDownTo(index);
      break;
    }
    return close === -1 ? this.end : close + 1;
  }

  private closeDownTo(depth: number): void {
    while (this.stack.length > depth) this.closeTop();
  }

  private currentAmbientScope(): ReadonlySet<string> | undefined {
    if (this.ambientScopeSnapshot !== null) return this.ambientScopeSnapshot;
    const scopes = new Set<string>(this.svelteRootNames);
    for (const ancestor of this.stack) ancestor.scopedNames.forEach((name) => scopes.add(name));
    for (const scope of this.svelteScopes) scope.names.forEach((name) => scopes.add(name));
    this.ambientScopeSnapshot = scopes.size > 0 ? scopes : undefined;
    return this.ambientScopeSnapshot;
  }

  private elementScopes(frame: OpenElement): ReadonlySet<string> | undefined {
    const ambient = this.currentAmbientScope();
    if (frame.scopedNames.size === 0) return ambient;
    const scopes = new Set<string>(ambient);
    frame.scopedNames.forEach((name) => scopes.add(name));
    return scopes;
  }

  private closeTop(): void {
    const frame = this.stack.pop();
    if (!frame) return;
    if (frame.scopedNames.size > 0) this.ambientScopeSnapshot = null;
    if (frame.isTransparent) return;
    this.top().children.push({
      tagName: frame.tagName,
      isIntrinsic: frame.isIntrinsic,
      attributes: frame.attributes,
      hasSpreadAttributes: frame.hasSpreadAttributes,
      ...(frame.staticText === undefined ? {} : { staticText: frame.staticText }),
      ...(textTrackedTags.has(frame.tagName) && !frame.hasPossibleDirectText && { hasOnlyElementChildren: true }),
      ...(frame.isConditional ? { isConditional: true } : {}),
      ...(frame.vuePre ? { vuePre: true } : {}),
      ...(frame.templateScopes?.size ? { scopedNames: frame.templateScopes } : {}),
      children: frame.children,
      line: frame.line,
      column: frame.column,
    });
  }

  private notifyRawHtml(
    frame: OpenElement,
    rawHtml: readonly { expression: string | undefined; offset: number }[] | undefined,
  ): void {
    const observer = this.observers?.rawHtml;
    if (frame.vueLiteral || !observer || !rawHtml?.length) return;
    const scopes = [...this.stack.map((ancestor) => ancestor.scopedNames), frame.scopedNames];
    for (const binding of rawHtml) {
      observer({ expression: binding.expression, ...this.lineAndColumn(binding.offset), scopes });
    }
  }

  private readStartTag(at: number, sfcWrapper: boolean): number {
    let nameEnd = at + 1;
    while (nameEnd < this.end && !isWhitespace(this.text[nameEnd]) && !'/>'.includes(this.text[nameEnd])) nameEnd++;
    const rawName = this.text.slice(at + 1, nameEnd);
    const tagName = this.dialect === 'html' ? rawName.toLowerCase() : rawName;
    const parsed = this.parseAttributes(nameEnd);
    if (this.dialect === 'html') this.applyImpliedClosures(tagName);
    const parent = this.top();
    const frame = this.openElement({
      tagName,
      matchKey: tagName,
      offset: at,
      attributes: parsed.attributes,
      hasSpreadAttributes: parsed.hasSpreadAttributes,
      // An ng-template renders only when instantiated, so its content is uncertain.
      isConditional:
        parsed.isConditional ||
        tagName === 'ng-template' ||
        this.svelteConditionalDepth > 0 ||
        (parent.isTransparent && parent.isConditional),
      isTransparent: isTransparentTag(tagName, this.dialect),
      vueLiteral: this.top().vueLiteral || parsed.vuePre,
      scopedNames: parsed.scopedNames,
    });
    // Rendered template wrappers disappear from the output, so carry v-pre into their children.
    // The SFC block itself is outside the compiled content.
    if (this.top().vuePre || (!sfcWrapper && parsed.vuePre)) frame.vuePre = true;
    const inheritedScopes = this.elementScopes(frame);
    if (inheritedScopes) frame.templateScopes = inheritedScopes;
    const isIntrinsicLower = intrinsicTagPattern.test(tagName);
    const selfCloses = selfClosesTag(this.dialect, this.stack, tagName, parsed.isSelfClosing);
    const hasNoChildren = selfCloses || (isIntrinsicLower && voidElements.has(tagName));
    const isTooDeep = this.stack.length > maxOpenElements;
    if (isTooDeep && !hasNoChildren && this.observers?.rawHtml) throw new TemplateNestingLimitError();
    this.notifyRawHtml(frame, parsed.rawHtml);
    this.setFrameStaticText(frame, tagName, parsed.next, selfCloses, parsed.isSelfClosing);
    if (hasNoChildren || isTooDeep) {
      this.stack.push(frame);
      this.closeTop();
      return parsed.next;
    }
    if (isIntrinsicLower && rawTextElements.has(tagName)) return this.readRawText(frame, parsed.next);
    if (frame.isTransparent) {
      frame.children = parent.children;
      if (textTrackedTags.has(parent.tagName)) parent.hasPossibleDirectText = true;
    }
    this.stack.push(frame);
    if (frame.scopedNames.size > 0) this.ambientScopeSnapshot = null;
    return parsed.next;
  }

  private setFrameStaticText(
    frame: OpenElement,
    tagName: string,
    contentStart: number,
    selfCloses: boolean,
    isSelfClosing: boolean,
  ): void {
    if (selfCloses) {
      if (tagName === 'title' && isSelfClosing) frame.staticText = '';
      return;
    }
    if (tagName === 'a') frame.staticText = this.literalText(contentStart, linkTextClosingTag);
    else if (tagName === 'caption') frame.staticText = this.literalText(contentStart, captionTextClosingTag);
  }

  /** The literal text up to a closing tag, or undefined when markup interrupts it. */
  private literalText(contentStart: number, closingTag: RegExp): string | undefined {
    closingTag.lastIndex = contentStart;
    const match = closingTag.exec(this.text);
    return match && contentStart + match[1].length < this.end ? match[1] : undefined;
  }

  private applyImpliedClosures(tagName: string): void {
    if (tagName === 'button') {
      const boundary = this.stack.findLastIndex(
        ({ matchKey }) =>
          matchKey === 'button' || buttonScopeBoundaries.has(matchKey) || foreignContentRoots.has(matchKey),
      );
      if (this.stack[boundary]?.matchKey === 'button') this.closeDownTo(boundary);
      return;
    }
    const closable = impliedClosures.get(tagName);
    if (!closable) return;
    while (this.stack.length > 1 && closable.has(this.top().matchKey)) this.closeTop();
  }

  /** Reads the body of script/style/textarea/title up to its end tag without looking for markup in it. */
  private readRawText(frame: OpenElement, bodyStart: number): number {
    const endTag = new RegExp(`</${frame.tagName}(?=[\\s/>])`, 'gi');
    endTag.lastIndex = bodyStart;
    const match = endTag.exec(this.text);
    const bodyEnd = match && match.index < this.end ? match.index : this.end;
    if (frame.tagName === 'script' && this.stack.length === 1 && match)
      this.observers?.script?.(this.text.slice(bodyStart, bodyEnd), frame.attributes);
    this.stack.push(frame);
    if (frame.tagName === 'title') {
      const text = this.text.slice(bodyStart, bodyEnd);
      if (!/[<{]/.test(text)) frame.staticText = text;
    }
    this.closeTop();
    const close = this.indexWithin('>', bodyEnd);
    return close === -1 ? this.end : close + 1;
  }

  private parseAttributes(from: number): ParsedAttributes {
    const parsed: ParsedAttributes = {
      attributes: [],
      hasSpreadAttributes: false,
      isConditional: false,
      isSelfClosing: false,
      next: this.end,
    };
    let index = from;
    while (index < this.end) {
      const character = this.text[index];
      if (isWhitespace(character)) index++;
      else if (character === '>') return { ...parsed, next: index + 1 };
      else if (character === '/' && this.text[index + 1] === '>')
        return { ...parsed, isSelfClosing: true, next: index + 2 };
      else if (character === '/') index++;
      else index = this.readAttribute(index, parsed);
    }
    return parsed;
  }

  /** Reads one attribute (or template statement inside the tag) at `index` into `parsed`; returns the next offset. */
  private readAttribute(index: number, parsed: ParsedAttributes): number {
    const serverEnd = this.skipServerMarkerInTag(index);
    if (serverEnd !== -1) {
      parsed.hasSpreadAttributes = true;
      return serverEnd;
    }
    if (this.dialect === 'svelte' && this.text[index] === '{') return this.readSvelteTagBrace(index, parsed);
    let nameEnd = index;
    while (nameEnd < this.end && !endsAttributeName(this.text, nameEnd)) nameEnd++;
    if (nameEnd === index) return index + 1;
    const rawName = this.text.slice(index, nameEnd);
    if (this.dialect === 'vue' && rawName === 'v-pre') parsed.vuePre = true;
    const { value, isBraced, next } = this.readAttributeValue(nameEnd);
    if (this.dialect === 'vue') {
      if (rawName === 'v-html' && value && this.observers?.rawHtml) {
        (parsed.rawHtml ??= []).push({ expression: decodeVueExpression(value), offset: index });
      } else {
        const names = vueScopeNames(rawName, value);
        if (names.length) (parsed.scopedNames ??= []).push(...names);
      }
    } else if (this.dialect === 'svelte' && rawName.startsWith('let:')) {
      (parsed.scopedNames ??= []).push(...bindingNames(value ?? rawName.slice(4)));
    }
    this.record(parsed, index, normalizeAttribute(this.dialect, rawName, value, isBraced));
    return next;
  }

  private skipServerMarkerInTag(index: number): number {
    if (this.dialect !== 'html') return -1;
    for (const [opener, closer] of serverTagMarkers) {
      if (!this.text.startsWith(opener, index)) continue;
      const close = this.indexWithin(closer, index + opener.length);
      return close === -1 ? this.end : close + closer.length;
    }
    return -1;
  }

  private readSvelteTagBrace(index: number, parsed: ParsedAttributes): number {
    const close = this.closingBrace(index);
    if (close === -1) return this.end;
    const inner = this.text.slice(index + 1, close - 1).trim();
    if (inner.startsWith('...')) parsed.hasSpreadAttributes = true;
    else if (/^[\w$]+$/.test(inner))
      this.record(parsed, index, { kind: 'attribute', name: inner.toLowerCase(), value: { kind: 'dynamic' } });
    return close;
  }

  private readAttributeValue(afterName: number): { value: string | undefined; isBraced: boolean; next: number } {
    let index = afterName;
    while (isWhitespace(this.text[index])) index++;
    if (this.text[index] !== '=') return { value: undefined, isBraced: false, next: afterName };
    index++;
    while (isWhitespace(this.text[index])) index++;
    const opener = this.text[index];
    if (opener === '"' || opener === "'") {
      const close = this.indexWithin(opener, index + 1);
      const valueEnd = close === -1 ? this.end : close;
      return { value: this.text.slice(index + 1, valueEnd), isBraced: false, next: Math.min(valueEnd + 1, this.end) };
    }
    if (opener === '{' && this.dialect === 'svelte') {
      const close = this.closingBrace(index);
      const valueEnd = close === -1 ? this.end : close;
      return { value: this.text.slice(index + 1, close === -1 ? valueEnd : close - 1), isBraced: true, next: valueEnd };
    }
    let valueEnd = index;
    while (valueEnd < this.end && !isWhitespace(this.text[valueEnd]) && this.text[valueEnd] !== '>') valueEnd++;
    // `<Foo bar=baz/>`: the slash closes the tag rather than belonging to the value.
    const closesTag = this.text[valueEnd] === '>' && this.text[valueEnd - 1] === '/' && valueEnd - 1 > index;
    return {
      value: this.text.slice(index, closesTag ? valueEnd - 1 : valueEnd),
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
      if (normalized.visibilityDirective) {
        const position = this.lineAndColumn(nameOffset);
        parsed.attributes.push({ name: normalized.visibilityDirective, value: { kind: 'dynamic' }, ...position });
      }
    } else if (normalized.kind === 'attribute') {
      const { line, column } = this.lineAndColumn(nameOffset);
      parsed.attributes.push({ name: normalized.name, value: normalized.value, line, column });
    }
  }
}

/**
 * Parses the region `[start, end)` of `text` as markup of the given dialect. `text` is always the full text of the file
 * (the document keeps it and every position refers to it), so a Vue `<template>` block or an inline Angular template
 * is addressed by its region rather than sliced out.
 */
function templateDocument(
  file: string,
  text: string,
  dialect: TemplateDialect,
  { start = 0, end = text.length, observers }: { start?: number; end?: number; observers?: TemplateObservers } = {},
): MarkupDocument {
  const roots = new TemplateParser(text, dialect, start, Math.min(end, text.length), undefined, observers).parse();
  return { file, roots, text, standaloneHtml: dialect === 'html' };
}

/** Parse the selected SFC block until its matching end tag, using the markup parser's normal token boundaries. */
function vueBlockDocument(file: string, text: string, start: number, observers?: TemplateObservers): MarkupDocument {
  return { file, text, roots: new TemplateParser(text, 'vue', start, text.length, undefined, observers).parse(true) };
}

function mappedAngularDocument(file: string, text: string, sourcePosition: PositionAt): MarkupDocument {
  const roots = new TemplateParser(text, 'angular', 0, text.length, sourcePosition).parse();
  return { file, text, roots };
}

export {
  TemplateBraceBudgetError,
  TemplateNestingLimitError,
  templateDocument,
  mappedAngularDocument,
  voidElements,
  vueBlockDocument,
};
