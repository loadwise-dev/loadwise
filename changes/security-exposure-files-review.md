---
section: Fixed
---

- A `package.json` or `vercel.json` whose closing brackets come first, or sit in comments or single-quoted strings, no longer stops the whole `sec` scan with a stack overflow.
- The Kubernetes kind-line check, the GitHub Actions untrusted-context search, the private key line count and the Jenkinsfile credential lookup stay linear on crafted input, so one hostile file can no longer stall a scan.
- `committed-secret` now finds OpenPGP private key blocks, `.env` names such as `DB_PASS`, `DB_PASSPHRASE`, `ENCRYPTION_KEY`, `SIGNING_KEY`, `APP_KEY` and `JWT_SECRET2`, random values that start with `/` or happen to contain `dev` or `todo`, and short passwords in URLs for remote hosts.
- `graphql-query-depth-unbounded` is no longer silenced by a schema field, resolver or comment named `cost` or `depth`.
- `error-stack-in-response` no longer reports a `stack` field of typed application data, such as a project's tech stack.
- `cookie-missing-security-flags` no longer treats cookies such as `residence`, `accessibility_mode` or `author` as session cookies.
- Files such as `Dockerfile.md`, `dockerfile.test.ts` and `Dockerfile.dockerignore` are no longer read as Dockerfiles, and a file with a language suffix such as `dockerfile.py` or `Dockerfile.go` is checked only when its first instruction is `FROM` or `ARG`. `COPY` of a `.pem` named as a public key, such as `jwt-public-key.pem` or `pubkey.pem`, is no longer reported as a secret, and an empty or comment line inside a continuation no longer ends the instruction.
- `prototype-pollution` accepts a guard that excludes `__proto__` and `constructor` (plus `prototype` when the target is a function), and lodash, lodash-es, dot-prop and object-path calls are contextual when the installed release already skips those keys.
- `react-dangerously-set-inner-html` now reviews JSON-LD `<script>` data unless `<` is escaped, and keeps the URL or form-field label of values passed inside object and array literals.
- `secret-in-url-query` reports shorthand axios params such as `{ params: { token } }`.
- `storage-object-public-acl` reports an S3 `PutPublicAccessBlock` that leaves both bucket-policy flags off or omitted.
- Compose files keep a service's datastore context across column-0 comments and keep ` #` inside quoted values.
- `// loadwise-reviewed` directives now work in Jenkinsfiles and Terraform files.
- `express-missing-helmet` looks for header middleware only in non-test sources of the server's own workspace package.
- `xml-external-entities` reports one finding per parser call.
