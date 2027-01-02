---
section: Changed
---

- `auth-route-without-rate-limit` shows by default when the route's handler verifies a password or one-time code and the scanned code shows no rate limiter, CAPTCHA or failed-attempt counter.
- `insecure-random-for-secret` shows by default when the value is named as a password, PIN, one-time or verification code, PKCE code verifier, API key, client secret, coupon code, or a reset, invitation, access, refresh, auth or CSRF token.
- `plaintext-password-storage` shows by default when a request password reaches the database through a driver or query builder that runs no model hooks, with no hashing on the way.
- `secret-in-log` shows by default when the logged value is a password, access or refresh token, API key, private key, card detail or secret environment variable, and nothing masks it.
