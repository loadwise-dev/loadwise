// The Svelte block scopes one template region opens: which names each `{#each}`, `{#await}`, `{#snippet}` or `{@const}`
// binds, when a block sits in content that may not render, and the scope snapshot the rules read for one element.
import { TemplateBraceBudgetError } from './template-braces.js';
import { bindingNames, svelteScopeNames } from './template-binding-scope.js';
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
const blockMarker = /^([#:/@])(\w+)\s*([\s\S]*)$/;
const conditionalOpeners = /^([#/])(if|each|await|snippet)\b/;

class SvelteScopeTracker {
  private readonly scopes: SvelteScope[] = [];
  private readonly rootNames = new Set<string>();
  private ambientSnapshot: ReadonlySet<string> | undefined | null = undefined;
  private conditionalDepth = 0;
  // Blocks opened past the nesting limit still close in order, but bind no names.
  private overflowDepth = 0;

  /** True while markup sits inside `{#if}`, `{#each}`, `{#await}` or a `{#snippet}` declaration. */
  get conditionalBlockOpen(): boolean {
    return this.conditionalDepth > 0;
  }

  /** Marks the cached ambient scope stale after a frame that binds names opens or closes. */
  markScopeChanged(): void {
    this.ambientSnapshot = null;
  }

  /** Reads the block marker of `content` and applies what it does to the current scope. */
  observeBrace(at: number, content: string, context: SvelteBraceContext): void {
    const marker = blockMarker.exec(content);
    if (!marker) return;
    const [, prefix, block, expression] = marker;
    if (prefix === '#') this.openBlock(block, expression, context);
    else if (prefix === '/') this.closeBlock(block);
    else if (prefix === ':') this.rebindBlock(block, expression);
    else this.observeContentBlock(at, block, expression, context);
  }

  // Markup inside {#if}, {#each}, {#await} or a {#snippet} declaration may not render, so elements there count as
  // conditional.
  trackConditional(content: string): void {
    const block = conditionalOpeners.exec(content);
    if (block?.[1] === '#') this.conditionalDepth++;
    else if (block && this.conditionalDepth > 0) this.conditionalDepth--;
  }

  /** The names every open scope contributes to an element at this point, cached until a scope changes. */
  currentAmbientScope(stack: readonly OpenElement[]): ReadonlySet<string> | undefined {
    if (this.ambientSnapshot !== null) return this.ambientSnapshot;
    const scopes = new Set<string>(this.rootNames);
    for (const ancestor of stack) ancestor.scopedNames.forEach((name) => scopes.add(name));
    for (const scope of this.scopes) scope.names.forEach((name) => scopes.add(name));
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
      return;
    }
    if (this.scopes.at(-1)?.block !== block) return;
    const popped = this.scopes.pop();
    if (popped && popped.names.size > 0) this.ambientSnapshot = null;
  }

  // `{:else}`, `{:then}` and `{:catch}` rebind the names of the scope they sit in.
  private rebindBlock(block: string, expression: string): void {
    if (this.overflowDepth > 0) return;
    const scope = this.scopes.at(-1);
    if (!scope) return;
    const hadNames = scope.names.size > 0;
    scope.names = new Set(svelteScopeNames(block, expression));
    if (hadNames || scope.names.size > 0) this.ambientSnapshot = null;
  }

  // The `{@...}` markers: `{@const}` binds names, `{@html}` hands its expression to the observer.
  private observeContentBlock(at: number, block: string, expression: string, context: SvelteBraceContext): void {
    if (block === 'const') this.declareConst(expression, context);
    else if (block === 'html' && expression) this.reportHtml(at, expression, context);
  }

  private declareConst(expression: string, context: SvelteBraceContext): void {
    const blockScope = this.overflowDepth === 0 ? this.scopes.at(-1) : undefined;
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
    return [this.rootNames, ...stack.map((frame) => frame.scopedNames), ...this.scopes.map((scope) => scope.names)];
  }

  private topFrame(stack: readonly OpenElement[]): OpenElement {
    return stack[stack.length - 1];
  }
}

export { SvelteScopeTracker };
export type { SvelteBraceContext };
