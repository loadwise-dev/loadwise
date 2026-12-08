---
section: Changed
---

- Security rule `dom-xss-sink` now covers Angular `ElementRef.nativeElement` HTML writes and `Renderer2.setProperty(el, 'innerHTML', html)`, the Solid `innerHTML={html}` prop, and Lit `unsafeHTML()`/`unsafeSVG()` directives. Each receiver is tied to its framework by import or declared type.
- Security rule `postmessage-missing-origin-check` now reads `window.onmessage = ...` handlers and Angular `@HostListener('window:message', ['$event'])` methods.
- Security rule `jsx-javascript-url` now reports Solid JSX, which renders `javascript:` URLs as written.
- Security rule `frontend-storage-secret-token` now reports credentials stored with React Native `AsyncStorage.setItem()`.
