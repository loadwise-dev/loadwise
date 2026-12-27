---
section: Fixed
---

- `loadwise check` no longer says that a project has no frontend sources when its JSX or its React or React Native code is in `.js`, `.mjs` or `.cjs` files. It checks their accessibility, or reports accessibility as incomplete with a note when the folder has no `tsconfig.json`, `jsconfig.json` or `package.json` to find them from.
- Accessibility is reported as incomplete when loose `.jsx` or `.tsx` files are left out beside packages without a frontend.
