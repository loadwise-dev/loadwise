---
id: insecure-cipher
title: insecure-cipher
description: "A cryptographic operation selects an insecure cipher or mode."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

`createCipher` or `createDecipher` (no IV), DES, RC2, RC4 or Blowfish algorithms, ECB mode, or a fixed string or `Buffer.alloc` IV in `createCipheriv`.

| Library       | Calls                                                                                                      | Flagged when                                                                                                                                       |
| ------------- | ---------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Node `crypto` | `createCipher`, `createDecipher`, `createCipheriv`, `createDecipheriv`                                     | as above                                                                                                                                           |
| `crypto-js`   | `DES`, `TripleDES`, `RC4`, `RC4Drop`, `Blowfish` `.encrypt`/`.decrypt`; any cipher's `.encrypt`/`.decrypt` | always for those ciphers; `mode: CryptoJS.mode.ECB` in the options                                                                                 |
| `node-forge`  | `forge.cipher.createCipher`, `forge.cipher.createDecipher`                                                 | `DES-*`, `3DES-*` or `AES-ECB`                                                                                                                     |
| WebCrypto     | `crypto.subtle.encrypt` (global, `globalThis`/`window`/`self`, or `subtle`/`webcrypto` from `node:crypto`) | `AES-GCM`/`AES-CBC` `iv` or `AES-CTR` `counter` is `new Uint8Array(n)`, a numeric array, `new TextEncoder().encode('literal')` or a fixed `Buffer` |

The crypto-js and node-forge calls must come from the package's import or `require`, including an inline `require('crypto-js').DES`, a required cipher subpath such as `require('crypto-js/aes')` and a `const` alias such as `const des = CryptoJS.DES` or `const cipher = forge.cipher`. The ECB mode may sit in a variable or a shorthand `{ mode }`. A fixed WebCrypto IV may also be a `Uint8Array` sized by a constant, an array or `Buffer.alloc(n)` filled with a constant through `.fill(1)`, or `TextEncoder` output imported from `node:util`. Options, algorithm objects and IVs held in `let` variables count when the file never assigns them again; a reassigned `let` IV is treated as changed.

A WebCrypto IV held in a variable that, before the call, is also passed to a call (such as `crypto.getRandomValues(iv)`), read through a member, copied to another variable, stored in an object property or array, or reassigned is treated as possibly random and not flagged, as is an algorithm object variable whose properties may be changed before the call. Uses after the call count only inside a loop around it or in another function, which may run first. Later properties and spreads that replace `iv` or `mode` are followed. Only `encrypt` is checked for WebCrypto, since decrypting needs the IV the message was sealed with. A fixed `Buffer` IV must come from the global `Buffer` or the one in `node:buffer`.

A one-argument `.fill()` with a literal string or constant arithmetic value fixes every byte of a recognized buffer or typed array. An inline full fill replaces the original fill supplied to `Buffer.alloc`. A namespace import of `node:util` also identifies `TextEncoder`.

Not checked:

- crypto-js `AES.encrypt(message, 'passphrase')`: the passphrase goes through OpenSSL's one-round MD5 key derivation, but with a random salt per message; whether that is weak depends on the passphrase, which the source does not show.
- crypto-js `Rabbit`: no practical break is known.
- A fixed IV in crypto-js (ignored when the key is a passphrase string) or in node-forge `cipher.start({ iv })`: the IV is set on a separate call or depends on the key type.
- node-forge's legacy `forge.des`/`forge.rc2` helpers.
- The source fix that switches Node `crypto` calls to `aes-256-gcm` is not offered for these libraries.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "insecure-cipher": "off" }
}
```
