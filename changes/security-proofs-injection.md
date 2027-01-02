---
section: Changed
---

Default scans now show a security injection finding when nothing visible checks the value first: a redirect to an unchecked request value, a request field used directly in a MongoDB query, request text matched by an exponential regular expression, or a request value written into SQL text. Other findings of these rules stay hidden.
