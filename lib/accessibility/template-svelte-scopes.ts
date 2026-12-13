// The Svelte block scopes one template region opens: which names each `{#each}`, `{#await}`, `{#snippet}` or `{@const}`
// binds, when a block sits in content that may not render, and the scope snapshot the rules read for one element.
import { TemplateBraceBudgetError } from './template-braces.js';
import { bindingNames, svelteScopeNames, unknownVueBinding } from './template-binding-scope.js';
import { maxOpenElements } from './template-element-model.js';
import type { OpenElement, PositionAt, TemplateObservers } from './template-element-model.js';

// A scope opened by a block tag: the names it binds and the element depth it was opened at.
interface SvelteScope {
  block: string;
  names: Set<string>;
  elementDepth: number;
}

// What one block marker needs from the parser: the open elements above it, the source positions, and the raw-HTML sink.
interface SvelteBraceContext {
  readonly stack: readonly OpenElement[];
  readonly lineAndColumn: PositionAt;
  readonly observers?: TemplateObservers;
}

// `{#if}`, `{:else if}`, `{/each}`, `{@html}` and `{@const}` all start with one of these markers and a word.
const blockMarker = /^([#:/@])(\w+)/;
const conditionalOpeners = /^([#/])(if|each|await|snippet)\b/;
// Names bound past the nesting limit are still tracked so a local helper that shadows an import hides no URL
// binding. Past this budget every name counts as unknown, so a pathological template cannot grow each scope snapshot.
const maxOverflowNames = 256;

class SvelteScopeTracker {
  private readonly scopes: SvelteScope[] = [];
  private readonly rootNames = new Set<string>();
  private ambientSnapshot: ReadonlySet<string> | undefined | null = undefined;
  private conditionalDepth = 0;
  private snippetDepth = 0;
  // Blocks opened past the nesting limit close in order without a tracked scope frame. Their names still shadow, so
  // they are collected until the outermost one closes. That over-approximates names from nested blocks that closed
  // earlier, which can only add contextual URL findings, never hide one.
  private overflowDepth = 0;
  private readonly overflowNames = new Set<string>();
  private overflowNamesFull = false;

  /** True while markup sits inside `{#if}`, `{#each}`, `{#await}` or a `{#snippet}` declaration. */
  get conditionalBlockOpen(): boolean {
    return this.conditionalDepth > 0;
  }

  /** True while markup sits inside a `{#snippet}` declaration, which the component it is passed to renders. */
  get snippetBlockOpen(): boolean {
    return this.snippetDepth > 0;
  }

  /** Marks the cached ambient scope stale after a frame that binds names opens or closes. */
  markScopeChanged(): void {
    this.ambientSnapshot = null;
  }

  /** Reads the block marker of `content` and applies what it does to the current scope. */
  observeBrace(at: number, content: string, context: SvelteBraceContext): void {
    const marker = blockMarker.exec(content);
    if (!marker) return;
    const [, prefix, block] = marker;
    const expression = content.slice(marker[0].length).trimStart();
    if (prefix === '#') this.openBlock(block, expression, context);
    else if (prefix === '/') this.closeBlock(block);
    else if (prefix === ':') this.rebindBlock(block, expression);
    else this.observeContentBlock(at, block, expression, context);
  }

  // Markup inside {#if}, {#each}, {#await} or a {#snippet} declaration may not render, so elements there count as
  // conditional.
  trackConditional(content: string): void {
    const block = conditionalOpeners.exec(content);
    if (!block) return;
    const snippetChange = block[2] === 'snippet' ? 1 : 0;
    if (block[1] === '#') {
      this.conditionalDepth++;
      this.snippetDepth += snippetChange;
    } else if (this.conditionalDepth > 0) {
      this.conditionalDepth--;
      this.snippetDepth = Math.max(0, this.snippetDepth - snippetChange);
    }
  }

  /** The names every open scope contributes to an element at this point, cached until a scope changes. */
  currentAmbientScope(stack: readonly OpenElement[]): ReadonlySet<string> | undefined {
    if (this.ambientSnapshot !== null) return this.ambientSnapshot;
    const scopes = new Set<string>(this.rootNames);
    for (const ancestor of stack) ancestor.scopedNames.forEach((name) => scopes.add(name));
    for (const scope of this.scopes) scope.names.forEach((name) => scopes.add(name));
    this.overflowNames.forEach((name) => scopes.add(name));
    this.ambientSnapshot = scopes.size > 0 ? scopes : undefined;
    return this.ambientSnapshot;
  }

  /** The ambient names plus the ones this element binds itself. */
  elementScopes(frame: OpenElement, stack: readonly OpenElement[]): ReadonlySet<string> | undefined {
    const ambient = this.currentAmbientScope(stack);
    if (frame.scopedNames.size === 0) return ambient;
    const scopes = new Set<string>(ambient);
    frame.scopedNames.forEach((name) => scopes.add(name));
    return scopes;
  }

  private openBlock(block: string, expression: string, context: SvelteBraceContext): void {
    if (this.scopes.length >= maxOpenElements) {
      if (context.observers?.rawHtml) throw new TemplateBraceBudgetError();
      this.recordOverflowNames(svelteScopeNames(block, expression));
      this.overflowDepth++;
      return;
    }
    const names = new Set(svelteScopeNames(block, expression));
    this.scopes.push({ block, names, elementDepth: context.stack.length });
    if (names.size > 0) this.ambientSnapshot = null;
  }

  private closeBlock(block: string): void {
    if (this.overflowDepth > 0) {
      this.overflowDepth--;
      if (this.overflowDepth === 0 && this.overflowNames.size > 0) {
        this.overflowNames.clear();
        this.overflowNamesFull = false;
        this.ambientSnapshot = null;
      }
      return;
    }
    if (this.scopes.at(-1)?.block !== block) return;
    const popped = this.scopes.pop();
    if (popped && popped.names.size > 0) this.ambientSnapshot = null;
  }

  // `{:else}`, `{:then}` and `{:catch}` rebind the names of the scope they sit in.
  private rebindBlock(block: string, expression: string): void {
    if (this.overflowDepth > 0) {
      this.recordOverflowNames(svelteScopeNames(block, expression));
      return;
    }
    const scope = this.scopes.at(-1);
    if (!scope) return;
    const hadNames = scope.names.size > 0;
    scope.names = new Set(svelteScopeNames(block, expression));
    if (hadNames || scope.names.size > 0) this.ambientSnapshot = null;
  }

  // An overflow block's bindings still shadow imported helpers in the bindings inside it, so keep the names. Past the
  // budget a name may be missing, so mark the scope unknown: a URL binding there is reported instead of suppressed.
  private recordOverflowNames(names: readonly string[]): void {
    if (this.overflowNamesFull) return;
    for (const name of names) {
      if (this.overflowNames.has(name)) continue;
      if (this.overflowNames.size >= maxOverflowNames) {
        this.overflowNamesFull = true;
        this.overflowNames.add(unknownVueBinding);
        this.ambientSnapshot = null;
        return;
      }
      this.overflowNames.add(name);
      this.ambientSnapshot = null;
    }
  }

  // The `{@...}` markers: `{@const}` binds names, `{@html}` hands its expression to the observer.
  private observeContentBlock(at: number, block: string, expression: string, context: SvelteBraceContext): void {
    if (block === 'const') this.declareConst(expression, context);
    else if (block === 'html' && expression) this.reportHtml(at, expression, context);
  }

  private declareConst(expression: string, context: SvelteBraceContext): void {
    // A `{@const}` past the nesting limit belongs to the overflow region: keep its names there so they stop
    // shadowing when that region closes instead of leaking into the root scope for the whole file.
    if (this.overflowDepth > 0) {
      this.recordOverflowNames(bindingNames(expression));
      return;
    }
    const blockScope = this.scopes.at(-1);
    const localScope = context.stack.length > 1 ? this.topFrame(context.stack).scopedNames : this.rootNames;
    const names = blockScope?.elementDepth === context.stack.length ? blockScope.names : localScope;
    const previousSize = names.size;
    for (const name of bindingNames(expression)) names.add(name);
    if (names.size !== previousSize) this.ambientSnapshot = null;
  }

  private reportHtml(at: number, expression: string, context: SvelteBraceContext): void {
    context.observers?.rawHtml?.({
      expression,
      ...context.lineAndColumn(at),
      scopes: this.htmlScopes(context.stack),
    });
  }

  private htmlScopes(stack: readonly OpenElement[]): readonly ReadonlySet<string>[] {
    return [
      this.rootNames,
      ...stack.map((frame) => frame.scopedNames),
      ...this.scopes.map((scope) => scope.names),
      this.overflowNames,
    ];
  }

  private topFrame(stack: readonly OpenElement[]): OpenElement {
    return stack[stack.length - 1];
  }
}

export { SvelteScopeTracker };
export type { SvelteBraceContext };
