---
id: angular-template-method-call
title: angular-template-method-call
description: "An Angular template binding calls a component method that loops over a collection, so the loop reruns on every change detection pass."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

An interpolation, property binding, structural directive or control-flow block (`{{ total() }}`, `[count]="lineCount()"`, `*ngIf="hasDiscount()"`, `@if (expensiveLines().length)`) in a component's inline or `templateUrl` template calls a method of that component, or reads a getter, whose body loops over a collection. The check follows calls between component members and recognizes loop statements and array operations such as `filter`, `map`, `reduce`, `sort` and `some`. Both `this.rows.reduce(...)` and `this.rows['reduce'](...)` count. A loop inside a callback the member only defines or returns, such as `return () => this.rows.sort(...)`, does not run when the binding is read and does not count. Neither does a method the body only references, such as `return this.calculate;`. Angular re-evaluates every binding on each change detection pass, so the loop reruns even when nothing it reads has changed.

Event bindings such as `(click)="checkout()"` run only on their event and are not reported, nor are methods that do no iteration, methods referenced only inside an HTML comment, names a template declares locally, object-literal keys such as `active` in `[ngClass]="{ active: isOn }"`, and pipe names such as `currency` in `{{ amount | currency }}`. The finding sits on the method or getter. When the effective `changeDetection` setting is `ChangeDetectionStrategy.OnPush`, the finding has lower confidence because the binding reruns only when that component is checked. The check respects later overrides, including properties in statically known spreads.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Compute the value once when its inputs change: a `computed()` signal, a field updated where the data changes (for example in `ngOnChanges` or after the request that loads it), or a pure pipe. Leave it when the collection always stays small.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-template-method-call": "off" }
}
```
