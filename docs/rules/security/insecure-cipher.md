---
id: insecure-cipher
title: insecure-cipher
description: "A cryptographic operation selects an insecure cipher or mode."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

`createCipher` or `createDecipher` (no IV), DES, RC2, RC4 or Blowfish algorithms, ECB mode, or a fixed string or `Buffer.alloc` IV in `createCipheriv`.

| Library       | Calls                                                                                                      | Flagged when                                                                                                                                       |
| ------------- | ---------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Node `crypto` | `createCipher`, `createDecipher`, `createCipheriv`, `createDecipheriv`                                     | as above                                                                                                                                           |
| `crypto-js`   | `DES`, `TripleDES`, `RC4`, `RC4Drop`, `Blowfish` `.encrypt`/`.decrypt`; any cipher's `.encrypt`/`.decrypt` | always for those ciphers; `mode: CryptoJS.mode.ECB` in the options                                                                                 |
| `node-forge`  | `forge.cipher.createCipher`, `forge.cipher.createDecipher`                                                 | `DES-*`, `3DES-*` or `AES-ECB`                                                                                                                     |
| WebCrypto     | `crypto.subtle.encrypt` (global, `globalThis`/`window`/`self`, or `subtle`/`webcrypto` from `node:crypto`) | `AES-GCM`/`AES-CBC` `iv` or `AES-CTR` `counter` is `new Uint8Array(n)`, a numeric array, `new TextEncoder().encode('literal')` or a fixed `Buffer` |

The crypto-js and node-forge calls must come from the package's import or `require`. A WebCrypto IV held in a variable that is also passed to a call (such as `crypto.getRandomValues(iv)`), read through a member or copied to another variable is treated as possibly random and not flagged, as is an algorithm object variable whose properties may be changed before the call. Later properties and spreads that replace `iv` or `mode` are followed. Only `encrypt` is checked for WebCrypto, since decrypting needs the IV the message was sealed with.

Not checked:

- crypto-js `AES.encrypt(message, 'passphrase')`: the passphrase goes through OpenSSL's one-round MD5 key derivation, but with a random salt per message; whether that is weak depends on the passphrase, which the source does not show.
- crypto-js `Rabbit`: no practical break is known.
- A fixed IV in crypto-js (ignored when the key is a passphrase string) or in node-forge `cipher.start({ iv })`: the IV is set on a separate call or depends on the key type.
- node-forge's legacy `forge.des`/`forge.rc2` helpers.
- The source fix that switches Node `crypto` calls to `aes-256-gcm` is not offered for these libraries.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "insecure-cipher": "off" }
}
```
