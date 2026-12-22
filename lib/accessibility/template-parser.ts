// The tolerant tokenizer that reads HTML files and Vue, Svelte and Angular templates into the element model: it never
// throws, ignores end tags that match nothing and closes elements left open at the end of the region.
import { intrinsicTagPattern, walkElements } from './markup.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';
import { AttributeScanner } from './template-attribute-scanner.js';
import type { TemplateDialect } from './template-attributes.js';
import { TemplateBraceBudgetError, svelteBraceEnd } from './template-braces.js';
import { maxOpenElements, TemplateNestingLimitError, textTrackedTags } from './template-element-model.js';
import type {
  OpenElement,
  OpenElementInit,
  ParsedAttributes,
  PositionAt,
  TemplateObservers,
} from './template-element-model.js';
import { htmlCommentEnd, isWhitespace, TemplateSource } from './template-source.js';
import { AngularBlockTracker } from './template-angular-blocks.js';
import { SvelteScopeTracker } from './template-svelte-scopes.js';
import type { SvelteBraceContext } from './template-svelte-scopes.js';
import {
  buttonScopeBoundaries,
  foreignContentRoots,
  impliedClosures,
  rawTextElements,
  specialEndTagBoundaries,
  voidElements,
} from './template-tag-tables.js';

// Integration points are namespace-specific: SVG's mtext is not a MathML text integration point.
const htmlIntegrationPointsByRoot: Readonly<Record<string, ReadonlySet<string>>> = {
  svg: new Set(['foreignobject']),
  math: new Set(['mi', 'mo', 'mn', 'ms', 'mtext']),
};

const linkTextClosingTag = /([^<{}]*)<\/a(?=[\s>])/iy;
const captionTextClosingTag = /([^<{}]*)<\/caption(?=[\s>])/iy;
const maxBracePasses = 4;
const rawTextCloser = /<\/(?:script|style|textarea|title)(?=[\s/>])/gi;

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

function templateTagName(rawName: string, dialect: TemplateDialect, sfcWrapper: boolean): string {
  // Vue component names inside the selected SFC block and Svelte component names are case-sensitive.
  return dialect === 'html' || dialect === 'angular' || sfcWrapper ? rawName.toLowerCase() : rawName;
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

// An element past the nesting limit is emitted on its own, so the names it binds shadow the elements until its end
// tag closes it, not the rest of the over-depth region.
interface DeepElementScope {
  matchKey: string;
  names: readonly string[];
}

class TemplateParser {
  private position: number;
  private readonly source: TemplateSource;
  private readonly stack: OpenElement[];
  private readonly attributes: AttributeScanner;
  private readonly scopes = new SvelteScopeTracker();
  private readonly braceContext: SvelteBraceContext;
  // The open elements past the nesting limit, which become siblings here: their bindings stay in scope until their end
  // tag instead of the enclosing element closing. A self-closing element has no content, so it binds nothing.
  private readonly deepScopes: DeepElementScope[] = [];
  private readonly deepNameCounts = new Map<string, number>();
  private deepNamesSnapshot: ReadonlySet<string> | undefined;
  // Past the scope budget every name written in the over-depth region is retained until the region closes, which can
  // only add contextual findings and keeps a pathological template from growing the per-element scopes.
  private deepScopesRetained = false;
  private braceWorkLeft: number;
  private truncatedVueScopes = false;
  private svelteUndefinedClicks?: Set<MarkupAttribute>;
  private svelteMayShadowUndefined = false;
  private readonly angularBlocks?: AngularBlockTracker;
  private nextRawTextCloser = -1;
  private readonly dialect: TemplateDialect;
  private readonly observers?: TemplateObservers;

  constructor(
    text: string,
    dialect: TemplateDialect,
    start: number,
    end: number,
    sourcePosition?: PositionAt,
    observers?: TemplateObservers,
  ) {
    this.dialect = dialect;
    this.observers = observers;

    this.position = start;
    this.braceWorkLeft = (end - start) * maxBracePasses;
    this.source = new TemplateSource(text, end, sourcePosition);
    if (dialect === 'angular') this.angularBlocks = new AngularBlockTracker(this.source);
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
    this.attributes = new AttributeScanner(
      dialect,
      this.source,
      (open) => this.closingBrace(open),
      Boolean(observers?.rawHtml),
      Boolean(observers?.vueLoopScope),
      observers?.attribute,
      (attribute) => (this.svelteUndefinedClicks ??= new Set()).add(attribute),
    );
    this.braceContext = { stack: this.stack, lineAndColumn: (offset) => this.source.lineAndColumn(offset), observers };
  }

  get nextOffset(): number {
    return this.position;
  }

  private readRegion(singleRoot: boolean): void {
    while (this.position < this.source.end) {
      const element = this.top();
      const next = this.readConstruct(this.position, singleRoot && this.stack.length === 1);
      if (textTrackedTags.has(element.tagName) && isPossibleButtonText(this.source.text, this.position, next))
        element.hasPossibleDirectText = true;
      this.position = next === -1 ? this.position + 1 : next;
      if (singleRoot && this.stack.length === 1) break;
    }
  }

  parse(singleRoot = false): MarkupElement[] {
    try {
      this.readRegion(singleRoot);
    } catch (error) {
      if (!(error instanceof TemplateBraceBudgetError) || !this.observers?.onBudgetExceeded) throw error;
      this.observers.onBudgetExceeded(error.message);
    }
    this.closeDownTo(1);
    const roots = this.stack[0].children;
    const undefinedClicks = this.svelteUndefinedClicks;
    if (undefinedClicks && !this.svelteMayShadowUndefined) {
      for (const element of walkElements(roots)) {
        if (
          !element.scopedNames?.has('undefined') &&
          element.attributes.some((attribute) => undefinedClicks.has(attribute))
        )
          element.attributes = element.attributes.filter((attribute) => !undefinedClicks.has(attribute));
      }
    }
    return roots;
  }

  private top(): OpenElement {
    return this.stack[this.stack.length - 1];
  }

  private openElement(init: OpenElementInit): OpenElement {
    const { tagName, matchKey, offset, attributes, hasSpreadAttributes, isConditional, isTransparent } = init;
    const { line, column } = this.source.lineAndColumn(offset);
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
    const character = this.source.text[at];
    if (character === '<') return this.readMarkup(at, sfcWrapper);
    if (this.angularBlocks) return this.readAngularConstruct(at, character, this.angularBlocks);
    if (character === '{') return this.readBrace(at);
    return -1;
  }

  private readAngularConstruct(at: number, character: string, blocks: AngularBlockTracker): number {
    if (character === '@') return blocks.openBlock(at);
    if (character === '}') {
      blocks.closeBrace();
      return at + 1;
    }
    if (character !== '{') return -1;
    const end = this.readBrace(at);
    if (end === -1) blocks.openBrace();
    return end;
  }

  private readMarkup(at: number, sfcWrapper: boolean): number {
    const text = this.source.text;
    const following = text[at + 1];
    const isServerHtml = this.dialect === 'html';
    if (isServerHtml && following === '%' && this.source.indexWithin('%>', at + 2) !== -1)
      return this.source.skipUntil('%>', at + 2);
    if (following === '?') return this.source.skipUntil(isServerHtml ? '?>' : '>', at + 2);
    if (text.startsWith('<!--', at)) {
      const end = htmlCommentEnd(text, at);
      return end === -1 ? this.source.end : Math.min(end, this.source.end);
    }
    if (text.startsWith('<![CDATA[', at)) return this.source.skipUntil(']]>', at + 9);
    if (following === '!') return this.source.skipUntil('>', at + 2);
    if (isServerHtml && following === '/' && text[at + 2] === '{') return this.source.skipUntil('>', at + 3);
    if (isServerHtml && following === '{') return this.skipDynamicTag(at);
    if (following === '/' && /[A-Za-z]/.test(text[at + 2] ?? '')) return this.readEndTag(at);
    if (/[A-Za-z]/.test(following ?? '')) return this.readStartTag(at, sfcWrapper);
    return -1;
  }

  /**
   * Skips `<{...}>` and its uncertain body. The body ends at the dynamic closing tag that balances the opening one; without it,
   * at the first literal raw-text closer, because the dynamic name may be `script` or `style` and a `/` does not
   * self-close those.
   */
  private skipDynamicTag(at: number): number {
    const parsed = this.attributes.parse(at + 1);
    // A server-rendered {{ name }} may emit a non-void HTML tag, where a slash does not close it.
    if (parsed.isSelfClosing && !this.source.text.startsWith('<{{', at)) return parsed.next;
    const closeStart = this.matchingDynamicCloser(parsed.next);
    if (closeStart !== -1) return this.source.skipUntil('>', closeStart + 3);
    if (parsed.isSelfClosing) return parsed.next;
    if (this.nextRawTextCloser < parsed.next) {
      rawTextCloser.lastIndex = parsed.next;
      this.nextRawTextCloser = rawTextCloser.exec(this.source.text)?.index ?? this.source.end;
    }
    return this.nextRawTextCloser < this.source.end ? this.source.skipUntil('>', this.nextRawTextCloser) : parsed.next;
  }

  /** The `</{` that closes the dynamic tag opened just before `from`, stepping over balanced dynamic tags inside. */
  private matchingDynamicCloser(from: number): number {
    let depth = 1;
    for (let cursor = from; ;) {
      const opener = this.source.indexWithin('<{', cursor);
      const closer = this.source.indexWithin('</{', cursor);
      if (closer === -1) return -1;
      if (opener === -1 || closer < opener) {
        depth--;
        if (depth === 0) return closer;
        cursor = closer + 3;
        continue;
      }
      const nested = this.attributes.parse(opener + 1);
      if (!nested.isSelfClosing) depth++;
      cursor = nested.next;
    }
  }

  private readBrace(at: number): number {
    if (this.dialect === 'svelte') {
      const end = this.closingBrace(at);
      if (end !== -1) {
        const content = this.source.text.slice(at + 1, end - 1).trimStart();
        // A snippet declaration binds its name in the containing scope, including earlier markup.
        if (/^#snippet\s+(?:undefined\b|\\u)/.test(content)) this.svelteMayShadowUndefined = true;
        this.scopes.trackConditional(content);
        this.observers?.svelteTag?.({ content, start: at, end });
        this.scopes.observeBrace(at, content, this.braceContext);
      }
      return end;
    }
    if (this.source.text[at + 1] === '#' && this.dialect === 'html') return this.source.skipUntil('#}', at + 2);
    if (this.source.text[at + 1] === '%' && this.dialect === 'html') {
      return this.source.indexWithin('%}', at + 2) === -1 ? -1 : this.source.skipUntil('%}', at + 2);
    }
    if (this.source.text[at + 1] !== '{' || this.source.indexWithin('}}', at + 2) === -1) return -1;
    if (this.dialect === 'vue' || this.dialect === 'angular') {
      const close = this.closingBrace(at + 1);
      return close !== -1 && close < this.source.end && this.source.text[close] === '}' ? close + 1 : -1;
    }
    return this.source.skipUntil('}}', at + 2);
  }

  /** The offset just after a balanced expression, or -1 if its closing brace is missing. */
  private closingBrace(open: number): number {
    if (this.source.indexWithin('}', open) === -1) return -1;
    const consume = (work: number) => {
      this.braceWorkLeft -= work;
      if (this.braceWorkLeft < 0) throw new TemplateBraceBudgetError();
    };
    const close = svelteBraceEnd(this.source.text, open, this.source.end, consume);
    return close === -1 ? -1 : close + 1;
  }

  private readEndTag(at: number): number {
    const text = this.source.text;
    let nameEnd = at + 2;
    while (nameEnd < this.source.end && !isWhitespace(text[nameEnd]) && !'/>'.includes(text[nameEnd])) nameEnd++;
    const rawName = text.slice(at + 2, nameEnd);
    const wrapper = this.dialect === 'vue' && this.stack.length === 2 && this.top().tagName === 'template';
    const matchKey = templateTagName(rawName, this.dialect, wrapper);
    const close = this.source.indexWithin('>', nameEnd);
    // An over-depth element is opened inside every element on the stack, so an end tag that names one closes it and the
    // over-depth scopes opened inside it before a same-named tracked ancestor, which stays open for its own end tag.
    if (this.deepScopes.some((scope) => scope.matchKey === matchKey)) {
      this.closeDeepScope(matchKey);
      return close === -1 ? this.source.end : close + 1;
    }
    const openIndex = this.stack.findLastIndex((frame, index) => index > 0 && frame.matchKey === matchKey);
    // In HTML, a label end tag is ignored if a special element is still open inside that label.
    if (
      this.dialect === 'html' &&
      matchKey === 'label' &&
      openIndex > 0 &&
      this.stack.some((frame, index) => index > openIndex && specialEndTagBoundaries.has(frame.tagName))
    )
      return close === -1 ? this.source.end : close + 1;
    if (openIndex > 0) this.closeDownTo(openIndex);
    // An end tag that matches nothing on the stack closes the over-depth element that opened it.
    else this.closeDeepScope(matchKey);
    return close === -1 ? this.source.end : close + 1;
  }

  private closeDownTo(depth: number): void {
    while (this.stack.length > depth) this.closeTop();
  }

  private closeTop(): void {
    const frame = this.stack.pop();
    if (!frame) return;
    if (this.stack.length <= maxOpenElements) this.closeDeepRegion();
    if (frame.scopedNames.size > 0) this.scopes.markScopeChanged();
    if (frame.isTransparent) return;
    const element: MarkupElement = {
      tagName: frame.tagName,
      isIntrinsic: frame.isIntrinsic,
      attributes: frame.attributes,
      hasSpreadAttributes: frame.hasSpreadAttributes,
      ...(frame.staticText === undefined ? {} : { staticText: frame.staticText }),
      ...(textTrackedTags.has(frame.tagName) && !frame.hasPossibleDirectText && { hasOnlyElementChildren: true }),
      // A template branch or loop body renders as the source shows whenever it renders, like a JSX branch; snippet and
      // ng-template content is left to the component that renders it, like a JSX render slot.
      ...(frame.isConditional
        ? { isConditional: true, ...(!frame.isTemplateContent && { rendersAsWritten: true }) }
        : {}),
      ...(frame.vuePre ? { vuePre: true } : {}),
      ...(frame.templateScopes?.size ? { scopedNames: frame.templateScopes } : {}),
      children: frame.children,
      line: frame.line,
      column: frame.column,
    };
    this.top().children.push(element);
    if (frame.vueLoop && !this.truncatedVueScopes)
      this.observers?.vueLoopScope?.(
        element,
        this.stack.map((ancestor) => ancestor.scopedNames),
      );
  }

  /** The names the open over-depth elements bind, as one snapshot shared by their siblings. */
  private currentDeepNames(): ReadonlySet<string> | undefined {
    if (this.deepNameCounts.size === 0) return undefined;
    this.deepNamesSnapshot ??= new Set(this.deepNameCounts.keys());
    return this.deepNamesSnapshot;
  }

  private openDeepScope(matchKey: string, names: ReadonlySet<string>): void {
    if (this.deepScopesRetained || this.deepScopes.length >= maxOpenElements) {
      this.deepScopesRetained = true;
      this.deepScopes.length = 0;
    } else {
      this.deepScopes.push({ matchKey, names: [...names] });
    }
    if (names.size === 0) return;
    for (const name of names) this.deepNameCounts.set(name, (this.deepNameCounts.get(name) ?? 0) + 1);
    this.deepNamesSnapshot = undefined;
  }

  /** Closes the innermost over-depth element this end tag names, and every element opened inside it. */
  private closeDeepScope(matchKey: string): void {
    const index = this.deepScopes.findLastIndex((scope) => scope.matchKey === matchKey);
    if (index < 0) return;
    while (this.deepScopes.length > index) this.popDeepScope();
  }

  private popDeepScope(): void {
    const scope = this.deepScopes.pop();
    if (!scope?.names.length) return;
    for (const name of scope.names) {
      const remaining = (this.deepNameCounts.get(name) ?? 1) - 1;
      if (remaining > 0) this.deepNameCounts.set(name, remaining);
      else this.deepNameCounts.delete(name);
    }
    this.deepNamesSnapshot = undefined;
  }

  private closeDeepRegion(): void {
    if (this.deepScopes.length === 0 && !this.deepScopesRetained && this.deepNameCounts.size === 0) return;
    this.deepScopes.length = 0;
    this.deepScopesRetained = false;
    this.deepNameCounts.clear();
    this.deepNamesSnapshot = undefined;
  }

  private notifyRawHtml(
    frame: OpenElement,
    rawHtml: readonly { expression: string | undefined; offset: number }[] | undefined,
  ): void {
    const observer = this.observers?.rawHtml;
    if (frame.vueLiteral || !observer || !rawHtml?.length) return;
    const scopes = [...this.stack.map((ancestor) => ancestor.scopedNames), frame.scopedNames];
    for (const binding of rawHtml) {
      observer({ expression: binding.expression, ...this.source.lineAndColumn(binding.offset), scopes });
    }
  }

  /** Markup inside a Svelte `{#if}` / `{#each}` / `{#await}` / `{#snippet}` or an Angular control-flow block. */
  private isInConditionalBlock(): boolean {
    return this.scopes.conditionalBlockOpen || this.angularBlocks?.conditionalBlockOpen === true;
  }

  /** Markup a component may render with its own arguments: a Svelte snippet or an Angular ng-template. */
  private isTemplateContent(tagName: string, parent: OpenElement): boolean {
    return (
      this.scopes.snippetBlockOpen ||
      tagName === 'ng-template' ||
      (parent.isTransparent && parent.isTemplateContent === true)
    );
  }

  private readStartTag(at: number, sfcWrapper: boolean): number {
    const text = this.source.text;
    let nameEnd = at + 1;
    while (nameEnd < this.source.end && !isWhitespace(text[nameEnd]) && !'/>'.includes(text[nameEnd])) nameEnd++;
    const rawName = text.slice(at + 1, nameEnd);
    const tagName = templateTagName(rawName, this.dialect, sfcWrapper);
    const parsed = this.attributes.parse(nameEnd, tagName);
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
        this.isInConditionalBlock() ||
        (parent.isTransparent && parent.isConditional),
      isTransparent: isTransparentTag(tagName, this.dialect),
      vueLiteral: this.top().vueLiteral || parsed.vuePre,
      scopedNames: parsed.scopedNames,
    });
    // Rendered template wrappers disappear from the output, so carry v-pre into their children.
    // The SFC block itself is outside the compiled content.
    if (this.top().vuePre || (!sfcWrapper && parsed.vuePre)) frame.vuePre = true;
    frame.isTemplateContent = parsed.externalThen || this.isTemplateContent(tagName, parent);
    const inheritedScopes = this.scopes.elementScopes(frame, this.stack);
    const deepNames = this.currentDeepNames();
    const scopes = deepNames ? new Set([...(inheritedScopes ?? []), ...deepNames]) : inheritedScopes;
    if (scopes?.size) frame.templateScopes = scopes;
    const isIntrinsicLower = intrinsicTagPattern.test(tagName);
    const selfCloses = selfClosesTag(this.dialect, this.stack, tagName, parsed.isSelfClosing);
    const hasNoChildren = selfCloses || (isIntrinsicLower && voidElements.has(tagName));
    const isTooDeep = this.stack.length > maxOpenElements;
    this.trackVueLoop(frame, parsed, isTooDeep);
    if (isTooDeep && !hasNoChildren && this.observers?.rawHtml) throw new TemplateNestingLimitError();
    this.notifyRawHtml(frame, parsed.rawHtml);
    this.setFrameStaticText(frame, tagName, parsed.next, selfCloses, parsed.isSelfClosing);
    if (hasNoChildren || isTooDeep) {
      if (isTooDeep && !hasNoChildren) this.openDeepScope(frame.matchKey, frame.scopedNames);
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
    if (frame.scopedNames.size > 0) this.scopes.markScopeChanged();
    return parsed.next;
  }

  /** Records `<li v-for>` for the per-loop scope observer, and stops reporting once the nesting limit truncates it. */
  private trackVueLoop(frame: OpenElement, parsed: ParsedAttributes, isTooDeep: boolean): void {
    if (parsed.vueLoop) frame.vueLoop = true;
    if (isTooDeep && this.observers?.vueLoopScope) this.truncatedVueScopes = true;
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
    const match = closingTag.exec(this.source.text);
    return match && contentStart + match[1].length < this.source.end ? match[1] : undefined;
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
    const match = endTag.exec(this.source.text);
    const bodyEnd = match && match.index < this.source.end ? match.index : this.source.end;
    if (frame.tagName === 'script' && this.stack.length === 1 && match) {
      if (this.dialect === 'svelte' || this.observers?.script) {
        const script = this.source.text.slice(bodyStart, bodyEnd);
        // An escaped identifier can also shadow the global. Keep the handler when script scope is uncertain.
        if (this.dialect === 'svelte' && /\bundefined\b|\\u/.test(script)) this.svelteMayShadowUndefined = true;
        this.observers?.script?.(script, frame.attributes, bodyStart, bodyEnd);
      }
    }
    this.stack.push(frame);
    if (frame.tagName === 'title') {
      const text = this.source.text.slice(bodyStart, bodyEnd);
      if (!/[<{]/.test(text)) frame.staticText = text;
    }
    this.closeTop();
    const close = this.source.indexWithin('>', bodyEnd);
    return close === -1 ? this.source.end : close + 1;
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

// Only top-level SFC blocks supply component styles. Reuse the tokenizer to skip comments,
// quoted attributes and script bodies without running template observers outside the template.
function hasVueStyleBlock(region: string): boolean {
  if (!/<style(?=[\s/>])/i.test(region)) return false;
  const blocks = new TemplateParser(region, 'vue', 0, region.length).parse();
  return blocks.some((block) => block.tagName.toLowerCase() === 'style');
}

// Only infer visibility from a single scoped block of flat class selectors. Conditional, nested and
// repeated rules can change the cascade, so leave their visibility unknown.
function vueClassDisplay(suffix: string): MarkupDocument['scopedDisplay'] {
  if (!suffix.includes('display')) return;
  const block = /^<style\s+scoped\s*>([^<]*)<\/style>$/.exec(suffix.trim());
  if (!block) return;
  const css = block[1].trim();
  if (css.includes('/*') || css.includes('\\')) return;
  const rule = /\.([a-zA-Z_][\w-]*)\s*\{([^{}]*)\}\s*/y;
  const seen = new Set<string>();
  const hidden = new Set<string>();
  const overrides = new Set<string>();
  while (rule.lastIndex < css.length) {
    const match = rule.exec(css);
    if (!match || seen.has(match[1])) return;
    seen.add(match[1]);
    if (/^display\s*:\s*none\s*;?$/.test(match[2].trim())) hidden.add(match[1]);
    else if (/(?:^|;)\s*(?:display|all)\s*:/i.test(match[2])) overrides.add(match[1]);
  }
  return hidden.size ? { hidden, overrides } : undefined;
}

/** Parse the selected SFC block until its matching end tag, using the markup parser's normal token boundaries. */
function vueBlockDocument(file: string, text: string, start: number, observers?: TemplateObservers): MarkupDocument {
  const parser = new TemplateParser(text, 'vue', start, text.length, undefined, observers);
  const roots = parser.parse(true);
  const suffix = text.slice(parser.nextOffset);
  const precedingStyles = hasVueStyleBlock(text.slice(0, start));
  const scopedDisplay = !precedingStyles && vueClassDisplay(suffix);
  return {
    file,
    text,
    componentStyles: precedingStyles || hasVueStyleBlock(suffix),
    ...(scopedDisplay && { scopedDisplay }),
    roots,
  };
}

function mappedAngularDocument(file: string, text: string, sourcePosition: PositionAt): MarkupDocument {
  const roots = new TemplateParser(text, 'angular', 0, text.length, sourcePosition).parse();
  return { file, text, roots };
}

export { mappedAngularDocument, templateDocument, vueBlockDocument };
