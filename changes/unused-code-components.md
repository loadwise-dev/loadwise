---
section: Fixed
---

- `unused-export` and `unreferenced-file` no longer report code that only `.vue`, `.svelte` or `.astro` files import, expo-router routes, React Native platform files or plugins named in an Expo app config.
- An `import()` or `require()` with a partly fixed path, such as `./jobs/${name}.js`, no longer hides unused code in the whole project. Only the files that path can name keep a lower confidence, so many real unused exports and files are shown again. A path with no fixed part still affects every file.
