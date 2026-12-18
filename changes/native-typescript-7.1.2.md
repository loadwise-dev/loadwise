---
section: Changed
---

The opt-in native engine (`--engine native`) now uses the stable TypeScript 7.1.2 compiler and bindings instead of 7.1.0-beta. The Loadwise code that locates the compiler executable follows the 7.1 API, which takes the Node modules as arguments.
