// Angular control-flow blocks (`@if`, `@switch`, `@for`, `@defer` and their branches) render one branch at a time, or
// not at all, so the element model marks the markup inside one as conditional, as it does for Svelte's `{#if}`.
import { isWhitespace } from './template-source.js';
import type { TemplateSource } from './template-source.js';

const blockOpener = /@(?:if|else(?:\s+if)?|switch|case|default|for|empty|defer|placeholder|loading|error)\b/y;
// `name@if.dev` in text is an e-mail address, not a block.
const precedingWordCharacter = /[\w$.@]/;

class AngularBlockTracker {
  // One entry per open brace: true when the brace opened a control-flow block, false for an ICU message brace.
  private readonly openBraces: boolean[] = [];
  private conditionalDepth = 0;
  private closingParentheses?: Map<number, number>;

  constructor(private readonly source: TemplateSource) {}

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
    this.closingParentheses ??= this.matchParentheses(open);
    return this.closingParentheses.get(open) ?? -1;
  }

  private skipLiteralOrComment(at: number): number {
    const { text, end } = this.source;
    if (text.startsWith('/*', at)) return this.source.skipUntil('*/', at + 2);
    if (text.startsWith('//', at)) return this.source.skipUntil('\n', at + 2);
    const quote = text[at];
    if (quote !== '"' && quote !== "'" && quote !== '`') return at;
    let cursor = at + 1;
    while (cursor < end) {
      if (text[cursor] === quote) return cursor + 1;
      cursor += text[cursor] === '\\' ? 2 : 1;
    }
    return end;
  }

  /**
   * Pairs every `(` from `from` to the region end with its balancing `)` in one pass. Scanning ahead once per opener
   * instead made each unclosed `@if (` walk to the end of the file. A pair depends only on the text after its `(`, and
   * the parser only moves forward, so the table built at the first opener serves every later one.
   */
  private matchParentheses(from: number): Map<number, number> {
    const pairs = new Map<number, number>();
    const unclosed: number[] = [];
    let cursor = from;
    while (cursor < this.source.end) {
      const character = this.source.text[cursor];
      if (unclosed.length > 0) {
        const next = this.skipLiteralOrComment(cursor);
        if (next > cursor) {
          cursor = next;
          continue;
        }
      }
      if (character === '(') unclosed.push(cursor);
      if (character === ')') {
        const open = unclosed.pop();
        if (open !== undefined) pairs.set(open, cursor + 1);
      }
      cursor++;
    }
    return pairs;
  }
}

export { AngularBlockTracker };
