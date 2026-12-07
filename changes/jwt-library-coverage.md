---
section: Changed
---

The JWT rules now cover jose, fast-jwt, passport-jwt and NestJS `JwtService` verify: `jwt-decode-for-auth` reports jose `decodeJwt` and fast-jwt decoders, `jwt-verify-without-algorithms` reports passport-jwt strategies and `JwtService` verify calls whose module pins no algorithms, `jwt-none-algorithm` reports jose `UnsecuredJWT` and a fast-jwt `none` signer, `jwt-sign-without-expiry` reports a jose `SignJWT` chain and fast-jwt signers without an expiry, and `jwt-weak-secret-literal` reports fast-jwt `key` and passport-jwt `secretOrKey` literals.
