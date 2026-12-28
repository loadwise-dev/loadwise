---
section: Changed
---

An Objective-C header (`.h`) is left out of the maintainability scan, as `.m` files are, instead of being reported as C that does not parse.

A `.h` header with C++ classes, namespaces or templates is parsed as C++, so it no longer makes a scan incomplete.
