---
id: a11y-button-missing-name
title: a11y-button-missing-name
description: "A native button has no accessible name."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A native button has no direct text, and each of its literal child elements is hidden or adds no text. A button with an explicit name or a potentially naming component remains quiet.

In WordPress JSX, `createInterpolateElement` can supply the text for a self-closing button. Loadwise recognizes the `button` entry when the translated message contains one literal label such as `<button>Save</button>`. An empty label or a format placeholder alone does not count.

A child adds no text when it is an empty `<i>` element, an empty `<span>` with an icon-font class, or a decorative `<img alt="">`, and it has no `aria-label`, `title` or `aria-labelledby` of its own. A span class counts as an icon class only when it is a Font Awesome (`fa`, `fas`, `far`, `fab`, `fal`, `fad`, `fat`, `fa-*`), Bootstrap Icons (`bi`, `bi-*`), Material Design Icons (`mdi`, `mdi-*`) or Glyphicons token, or contains `icon` or `icons` as a whole segment between hyphens or underscores (`material-icons`, `icon_close`), so `lexicon` and `iconify` do not. An `<i>` or `<span>` with text, an expression child, a spread or a computed class is not treated as an empty icon.

An inline `<svg>` with only basic shapes such as `<path>` and `<circle>`, optionally grouped in `<g>`, adds no text unless the SVG or its children supply a name. For example, `<button><svg><path /></svg></button>` needs a label. For a visible SVG, the rule leaves the button unreported if the SVG contains a `<title>`, `<text>`, a `<use>` reference or a component that could supply a name.

A blank `aria-label`, `title` or `aria-labelledby` does not name the button. In a complete HTML document, neither does an `aria-labelledby` whose IDs are all missing from the document. A computed value still counts as a possible name.

In JSX, a button inside a branch (`open && <button>`, `a ? <button> : null`) or returned from a `map` or `flatMap` callback (matched by method name) is checked like unconditional markup, because it renders as written. A button passed as a prop, in a render slot, returned from a function child, or returned from a callback handed to any other helper stays unreported, because the receiving component may name it.

A button also stays quiet when a directive or library attribute can render its text at runtime: PrimeNG `label`, ngx-translate `translate` or `[translate]` with a key, custom Vue directives such as `v-t`, Svelte actions, Thymeleaf `th:text` and `th:utext`, AngularJS `ng-bind`, Knockout `data-bind`, `data-i18n*` and `data-l10n-id`. The native `translate="yes"` and `translate="no"` supply no text.

The rule skips buttons hidden by inline styles, in statically inert subtrees or initially closed dialogs and popovers, and outside the first summary of collapsed details. In JSX, it also skips a button template passed to a Base UI style `render` prop, because the component fills it with its own children and label: `render={<button />}`, `{ render: <button /> }` in an object such as story args, or a local function called as `render={owner()}` that returns the button. The prop is recognized by the name `render` and the function by its name in the same file. An Astro button is checked only when it has element children and no text, such as an icon-only button. An empty Astro `<button />` and a button with `set:text` or `set:html` stay quiet.

An element that a class takes off the page is skipped: a `hidden` or `d-none` utility with no class that shows it again, or a CSS-module class whose only rule is `display: none`. Plain and server-rendered HTML pages are read as written, because scripts often remove such classes.

## How to review or fix

Give the button visible text or an accessible label that describes what it does.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-button-missing-name": "off" }
}
```
