---
section: Fixed
---

- `unbounded-promise-all` treats `Promise.all(jobs)`, where `jobs` is a single-use `const` holding a mapped call, like the inline `Promise.all(items.map(...))`: mapping a small literal array stays quiet in both spellings and mapping request data is reported in both.
- `payment-missing-idempotency-key` reports a raw Stripe `fetch` or Axios request whose `Idempotency-Key` header is a string literal or a `const` holding one, and a literal `axios.defaults.headers.post['Idempotency-Key']`, because one key reused for every payment makes Stripe replay the first response. The message explains that the key must be unique per operation.
