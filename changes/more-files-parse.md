---
section: Fixed
---

- A file that uses an import assertion (`import data from './data.json' assert { type: 'json' }`) is checked instead of being reported as unparsed.
- The metadata files macOS writes beside others on some volumes (`._name.js`) are no longer read as source.
- C++ files that use `->*`, `__has_include` in a preprocessor condition, or the JNI macros `JNIEXPORT` and `JNICALL` are checked instead of being reported as unparsed.
