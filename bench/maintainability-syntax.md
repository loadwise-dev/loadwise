# Maintainability native syntax pilot

The maintainability scanner uses TypeScript's JavaScript parser. This pilot measures parser startup, parsing plus syntax-tree traversal, and node range parity against the vendored TypeScript native SDK. Neither backend runs maintainability rules in this harness. The scanner's engine selection is unchanged.

From a Loadwise checkout with its dependencies and the optional native compiler installed, run each pair in a separate process:

```sh
node bench/maintainability-syntax.mjs js js
node bench/maintainability-syntax.mjs native js
node bench/maintainability-syntax.mjs js ts
node bench/maintainability-syntax.mjs native ts
node bench/maintainability-syntax.mjs js mixed
node bench/maintainability-syntax.mjs native mixed
```

The pilot selects tracked project sources smaller than or equal to 48 KiB. It loads file contents before timing. First-file time includes loading the selected compiler and walking one file. The five warm passes reuse the compiler instance. A separate pass hashes each node's full start, token start, end, line and column in traversal order. Retained native source files are released after each parse.

## One Windows x64 run

The pilot used Loadwise 0.8.0 revision `83bcb3be` from December 3, 2026. Node v26.13.1 used bundled TypeScript 6.0.3 and native TypeScript 7.1.0-beta. Times are milliseconds.

| Workload   | Files | First file JS / native | Warm median JS / native |
| ---------- | ----: | ---------------------: | ----------------------: |
| JavaScript |    17 |              198 / 244 |                 21 / 27 |
| TypeScript |    48 |              213 / 228 |                 67 / 45 |
| Mixed      |    41 |              199 / 331 |                 40 / 34 |

All three workloads had matching node counts and range fingerprints. The synthetic CRLF and Unicode fixture and the incomplete TypeScript fixture also matched. The bundled parser returned two diagnostics for the incomplete fixture. The native retained source file did not expose a parse diagnostics array. The harness reports that case as JSON `null`.

Full scanner evaluation still requires running the same maintainability analysis with a native adapter, including malformed-file handling, unused-binding decisions, dependency data, and identical site-fix results. The existing native project API can supply syntactic diagnostics, whose cost would need to be included in the end-to-end comparison.

## Parity results and go/no-go

The single run above is the only data. Node counts and range fingerprints (start, token start, end, line and column per node, without node kinds or parent-child links) matched on all three workloads (JavaScript 17 files, TypeScript 48, mixed 41), and the CRLF, Unicode and incomplete fixtures also matched. Native was slower on first file (JavaScript 244 vs 198 ms, mixed 331 vs 199 ms, TypeScript 228 vs 213 ms) and on JavaScript warm passes (27 vs 21 ms). It was faster on warm TypeScript (45 vs 67 ms) and mixed (34 vs 40 ms). The benchmark does not run maintainability rules on either backend.

Conclusion: no-go for now on adopting a native syntax backend or exposing an engine switch. Node counts and ranges match on the tested inputs, but the range fingerprint omits node kinds and parent-child relationships, so full syntax-tree parity is not established. In addition, the speed benefit is mixed and limited to warm passes, and the cold start is slower, which matters for one-shot CLI and hook runs. Still missing before reconsidering:

- the same maintainability analysis run through a native adapter, with identical findings and site-fix results on the corpus;
- malformed-file handling, since the native retained source file exposes no parse diagnostics array;
- unused-binding decisions and dependency data on the native path;
- an end-to-end timing that includes native syntactic diagnostics, on more than one platform;
- a maintainer decision on the required parity level and whether an engine switch is a supported product surface.
