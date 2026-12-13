---
section: Added
---

- The `accessibility.components` setting in `loadwise.config.json` maps a design-system component to the native element it renders, such as `{ "Image": "img", "Button": "button" }`, so accessibility rules check `<Image>` and `<Button>` like `<img>` and `<button>`.
- `loadwise explain` and SARIF output now list the WCAG 2.2 success criteria each accessibility rule relates to, such as `WCAG 2.2: 1.1.1` and the tag `wcag-1.1.1`.
