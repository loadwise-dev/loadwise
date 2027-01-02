---
section: Changed
---

Security rules `ssrf-request-url` and `cookie-missing-security-flags` now show their proven findings by default: a request value that picks an unchecked host, and a session or token cookie set with no options on an Express response.
