---
section: Changed
---

- `a11y-html-missing-lang` is a lower-confidence finding when an early classic inline script in a plain HTML page sets `document.documentElement.lang` (or calls `setAttribute('lang', …)`) to a proven language before any visible content. The finding stays visible with `--all-findings` and says to verify that the script runs first. Conditional, late, deferred, external, module or shadowed writes still report the finding at full confidence.
