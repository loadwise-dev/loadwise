---
id: dom-xss-sink
title: dom-xss-sink
description: "Untrusted or dynamic HTML reaches innerHTML, outerHTML, insertAdjacentHTML, document.write, createContextualFragment, Angular Renderer2.setProperty, the Solid innerHTML prop or Lit unsafeHTML (DOM XSS)."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Untrusted or dynamic HTML is written to innerHTML, outerHTML, insertAdjacentHTML, document.write or createContextualFragment, which allows DOM-based XSS.

Receivers are recognized by their DOM library types or by their framework import, never by variable names:

- Plain DOM code in any framework: an element, shadow root, document or range typed by the DOM library.
- Angular: `innerHTML`, `outerHTML` and `insertAdjacentHTML` on `ElementRef.nativeElement`, which Angular types `any`, when the receiver is an `ElementRef` from `@angular/core` (by its declared type, or by its annotation when Angular's types are not installed); and `Renderer2.setProperty(el, 'innerHTML' | 'outerHTML', html)`.
- Solid: the `innerHTML={html}` prop on an intrinsic element, when the file's JSX is Solid's: a `@jsxImportSource solid-js` pragma, a `solid-js` import, or a nearest package.json that declares `solid-js` and no React or Preact.
- Lit: `unsafeHTML(html)`, `unsafeSVG(svg)` and `unsafeMathML(markup)` imported from `lit/directives/*` or `lit-html/directives/*`.

Not covered: Vue and Svelte component scripts (only `.ts` and `.js` modules are read today), Lit `.innerHTML=${html}` property bindings, Solid `prop:innerHTML`, and an `ElementRef` reached only through `inject()` or `viewChild()` when Angular's types are not installed, because the value is then untyped.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dom-xss-sink": "off" }
}
```
