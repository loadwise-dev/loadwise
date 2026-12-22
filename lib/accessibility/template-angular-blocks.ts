// Angular control-flow blocks (`@if`, `@switch`, `@for`, `@defer` and their branches) render one branch at a time, or
// not at all, so the element model marks the markup inside one as conditional, as it does for Svelte's `{#if}`.
import { angularConditionEnd } from './template-braces.js';
import { isWhitespace } from './template-source.js';
import type { TemplateSource } from './template-source.js';

const blockOpener = /@(?:if|else(?:\s+if)?|switch|case|default|for|empty|defer|placeholder|loading|error)\b/y;
// `name@if.dev` in text is an e-mail address, not a block.
const precedingWordCharacter = /[\w$.@]/;

class AngularBlockTracker {
  // One entry per open brace: true when the brace opened a control-flow block, false for an ICU message brace.
  private readonly openBraces: boolean[] = [];
  private conditionalDepth = 0;
  private readonly closingParentheses = new Map<number, number>();
  private scannedUntil = 0;
  private readonly source: TemplateSource;

  constructor(source: TemplateSource) {
    this.source = source;
  }

  /** True while markup sits inside a control-flow block. */
  get conditionalBlockOpen(): boolean {
    return this.conditionalDepth > 0;
  }

  /** The offset just after the `{` of a block opened at `at`, or -1 when `at` opens no block. */
  openBlock(at: number): number {
    const { text } = this.source;
    if (at > 0 && precedingWordCharacter.test(text[at - 1])) return -1;
    blockOpener.lastIndex = at;
    if (!blockOpener.test(text)) return -1;
    let cursor = this.skipWhitespace(blockOpener.lastIndex);
    if (text[cursor] === '(') cursor = this.skipWhitespace(this.closingParenthesis(cursor));
    if (cursor === -1 || cursor >= this.source.end || text[cursor] !== '{') return -1;
    this.openBraces.push(true);
    this.conditionalDepth++;
    return cursor + 1;
  }

  /** Records a brace that opens no block, so its closing brace does not end the enclosing block. */
  openBrace(): void {
    this.openBraces.push(false);
  }

  closeBrace(): void {
    if (this.openBraces.pop()) this.conditionalDepth--;
  }

  private skipWhitespace(from: number): number {
    if (from === -1) return -1;
    let cursor = from;
    while (cursor < this.source.end && isWhitespace(this.source.text[cursor])) cursor++;
    return cursor;
  }

  /** The offset just after the `)` balancing the `(` at `open`, or -1 when the region does not close it. */
  private closingParenthesis(open: number): number {
    if (open >= this.scannedUntil)
      this.scannedUntil = angularConditionEnd(this.source.text, open, this.source.end, this.closingParentheses);
    return this.closingParentheses.get(open) ?? -1;
  }
}

export { AngularBlockTracker };
