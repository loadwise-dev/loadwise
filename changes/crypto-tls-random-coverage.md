---
section: Changed
---

`insecure-cipher` now covers crypto-js DES, TripleDES, RC4, RC4Drop and Blowfish helpers and ECB mode, node-forge `DES-*`, `3DES-*` and `AES-ECB` ciphers, and fixed IVs or counters passed to WebCrypto `subtle.encrypt`; `tls-verification-disabled` reports the MongoDB `tlsAllowInvalidCertificates`, `tlsAllowInvalidHostnames`, `tlsInsecure` and `sslValidate` options and connection-string parameters; and `insecure-random-for-secret` reports `nanoid/non-secure` and shortid output that becomes a token, code or secret.
