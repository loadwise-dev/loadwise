// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const descriptionByRule = {
  'angular-bypass-security-trust':
    "DomSanitizer.bypassSecurityTrust* is called on a dynamic value, which turns off Angular's built-in sanitization.",
  'auth-route-without-rate-limit': 'A login, signup or password-reset route has no rate limiter.',
  'azure-pipelines-script-injection':
    'An Azure Pipelines script pastes a commit message or branch name into its text with a $(...) macro.',
  'bcrypt-low-cost': 'A bcrypt password hash uses a work factor below the recommended minimum.',
  'bitbucket-pipelines-script-injection':
    'A Bitbucket Pipelines script passes the branch name to eval or inline code, which parses it as commands.',
  'bitbucket-pipelines-unpinned-image': 'A Bitbucket Pipelines build image has no version tag or uses :latest.',
  'circleci-script-injection':
    'A CircleCI run command pastes a branch name or commit text into its text, or passes it to eval or inline code.',
  'circleci-unpinned-image': 'A CircleCI Docker executor image has no version tag or uses :latest.',
  'circleci-unpinned-orb': 'A CircleCI orb is used at the moving @volatile or a dev: version.',
  'client-env-secret-exposed':
    'A secret-named env variable is read under a browser prefix (NEXT_PUBLIC_, VITE_, REACT_APP_...), so the build ships it to every visitor.',
  'code-injection': 'Request-controlled input becomes source code evaluated by the application.',
  'command-injection': 'Request-controlled input reaches a shell command string.',
  'committed-secret': 'A tracked file contains a value that appears to be a credential.',
  'compose-hardcoded-secret': 'A Docker Compose service supplies a secret as a literal environment value.',
  'config-cors-credentials-any-origin':
    'A web server or hosting config sends Access-Control-Allow-Credentials: true with a wildcard or echoed request origin.',
  'config-unsafe-security-header':
    "A web server or hosting config sets a security header to a value that disables it, such as X-Frame-Options: ALLOWALL or CSP 'unsafe-eval'.",
  'cookie-missing-security-flags': 'A sensitive cookie is set without the expected security attributes.',
  'cors-credentials-any-origin': 'A credentialed CORS response allows arbitrary origins.',
  'cors-origin-regex-unanchored': 'A CORS origin regex also accepts look-alike hosts.',
  'csharp-binaryformatter-request-deserialization':
    'Legacy BinaryFormatter.Deserialize consumes an ASP.NET Core request stream.',
  'csharp-ef-from-sql-raw':
    'FromSqlRaw or ExecuteSqlRaw receives a concatenated or interpolated string, risking SQL injection.',
  'csharp-process-start':
    'Process.Start launches an external process and risks command injection with untrusted arguments.',
  'database-error-in-response': 'An HTTP response includes a raw database error message.',
  'dependency-known-vulnerability': 'A resolved dependency version is listed in a published vulnerability advisory.',
  'discarded-signature-verification-result':
    'A standalone call discards the result of Node.js synchronous signature verification.',
  'dockerfile-add-remote-url': 'A Dockerfile ADD instruction retrieves a resource from a remote URL.',
  'dockerfile-npm-install':
    'A Dockerfile runs `npm install` after copying the lockfile, so the image can resolve versions the lockfile does not pin.',
  'dockerfile-runs-as-root': 'The final image selects root or inherits an unverified base-image user.',
  'dockerfile-secret-in-build': 'A Dockerfile exposes a secret through a build argument or environment variable.',
  'dockerfile-unpinned-base-image': 'A Dockerfile uses a base image reference that can change between builds.',
  'dom-xss-sink':
    'Untrusted or dynamic HTML reaches an innerHTML-style DOM sink or a framework raw-HTML API (DOM XSS).',
  'drizzle-scope-unverified': 'A Drizzle operation lacks the row scope required by the declared policy.',
  'drizzle-sql-raw-dynamic': 'A dynamic SQL fragment reaches Drizzle without parameter binding.',
  'error-stack-in-response': 'An HTTP response includes an internal error stack.',
  'escape-replace-incomplete':
    'A hand-written string escape replaces only the first match, or escapes a delimiter without escaping backslashes first.',
  'express-cookie-auth-missing-csrf':
    'Cookie-based session or auth is paired with state-changing routes without CSRF protection or `sameSite: "strict"`.',
  'express-missing-helmet':
    'A Node server (Express, NestJS, Fastify, Koa or Hono) starts without security headers middleware (contextual: a proxy may set them).',
  'frontend-storage-secret-token':
    'A token, JWT, password or API key is stored in web storage or React Native AsyncStorage, where scripts or device backups can read it.',
  'github-actions-pull-request-target-checkout':
    'A pull_request_target or workflow_run workflow checks out the pull request code with the base repository secrets.',
  'github-actions-script-injection':
    'A workflow script expands attacker-controlled event text such as an issue title or branch name.',
  'github-actions-unpinned-action':
    'A workflow runs a third-party action from a tag or branch instead of a commit SHA.',
  'gitlab-ci-script-injection':
    'A GitLab CI script passes commit, merge request or branch text to eval or inline code, which parses it as commands.',
  'gitlab-ci-unpinned-image': 'A GitLab CI job image has no version tag or uses :latest.',
  'gitlab-ci-unpinned-include':
    'A GitLab CI include loads another project, a remote URL or a component from a moving branch or version.',
  'go-exec-command-shell': 'exec.Command invokes a shell, which risks command injection.',
  'go-sql-sprintf-injection': 'SQL text formatted with fmt.Sprintf risks SQL injection.',
  'go-tls-insecure-skip-verify':
    'Setting InsecureSkipVerify: true on tls.Config disables TLS certificate verification.',
  'graphql-batching-unbounded':
    'GraphQL query batching is enabled without a batch size, query depth, or cost/complexity limit.',
  'graphql-introspection-enabled': 'A GraphQL server explicitly enables schema introspection.',
  'graphql-query-depth-unbounded': 'A GraphQL server accepts queries of any depth.',
  'hardcoded-secret': 'The source supplies a literal credential or cryptographic secret.',
  'hosting-redirect-external-wildcard':
    'A vercel.json, netlify.toml or _redirects redirect takes its destination host from the request path (open redirect).',
  'insecure-cipher': 'A cryptographic operation selects an insecure cipher or mode.',
  'insecure-deserialization': 'Request data is deserialized by a library that can rebuild and run functions from it.',
  'insecure-random-for-secret': 'A sensitive token or secret uses a non-cryptographic random source.',
  'java-des-cipher': 'A JCA Cipher factory explicitly selects DES.',
  'java-objectinputstream-request-deserialization':
    'Java ObjectInputStream.readObject consumes a servlet request body.',
  'java-runtime-exec':
    'Runtime.getRuntime().exec runs an OS command and risks command injection with untrusted arguments.',
  'java-sql-string-concat': 'A SQL query built by string concatenation risks SQL injection.',
  'jenkinsfile-credential-interpolation':
    'A Jenkinsfile shell step interpolates a bound credential with a Groovy double-quoted string.',
  'jenkinsfile-script-injection':
    'A Jenkinsfile shell step interpolates a branch name, pull request field or build parameter into its script.',
  'js-yaml-unsafe-schema': 'A resolved js-yaml loader enables JavaScript-specific YAML constructors.',
  'jsx-javascript-url':
    'In React 18 and older, Preact or Solid, a URL search parameter or location hash starts a JSX href, action or iframe src (javascript: XSS).',
  'jwt-decode-for-auth': 'Authentication uses decoded JWT claims without verifying the token signature.',
  'jwt-none-algorithm': 'JWT signing or verification allows an unsigned token.',
  'jwt-sign-without-expiry': 'A signed JWT has no explicit expiration.',
  'jwt-verify-without-algorithms': 'JWT verification does not restrict the accepted signing algorithms.',
  'jwt-weak-secret-literal':
    'JWT signing or verification uses a short (< 32 chars) or weak literal secret susceptible to brute-force forgery.',
  'knex-raw-dynamic-text': 'A dynamic SQL fragment reaches Knex without parameter binding.',
  'knex-scope-unverified': 'A Knex query lacks the row scope required by the declared policy.',
  'kubernetes-privileged-container': 'A Kubernetes workload explicitly requests a privileged container.',
  'kysely-scope-unverified': 'A Kysely read lacks the row scope required by the declared policy.',
  'kysely-sql-raw-dynamic': 'A dynamic value reaches a Kysely `sql` helper that does not bind it.',
  'ldap-filter-injection':
    'Request data reaches an LDAP search filter without RFC 4515 filter escaping or a filter builder.',
  'mass-assignment': 'An unfiltered request body reaches a persistence operation.',
  'mikro-orm-dynamic-query-text': 'Dynamic SQL text reaches MikroORM without parameter binding.',
  'mikro-orm-scope-unverified': 'A MikroORM operation lacks the row scope required by the declared policy.',
  'mongodb-scope-unverified': 'A MongoDB collection call lacks the row scope required by the declared policy.',
  'mongoose-scope-unverified': 'A Mongoose model call lacks the row scope required by the declared policy.',
  'mysql-dynamic-query-text': 'Dynamic SQL text reaches a MySQL client without parameter binding.',
  'mysql-object-placeholder-injection': 'Request data that can be an object is bound to a MySQL `?` placeholder.',
  'nest-validation-without-whitelist': 'A NestJS ValidationPipe permits properties outside the validated DTO.',
  'next-image-any-remote-host':
    "A Next.js images.remotePatterns entry sets hostname '**', so the image optimizer fetches and serves any host (open proxy).",
  'nginx-proxy-pass-request-host':
    'An Nginx proxy_pass takes its upstream host from a client-sent value such as $http_host or a query argument.',
  'nosql-operator-injection': 'Request data can introduce query operators into a NoSQL filter.',
  'open-redirect': 'An HTTP redirect destination is controlled by request data.',
  'package-script-remote-code':
    'A package.json install lifecycle script downloads code and runs it, for example `curl ... | sh`.',
  'package-script-tls-verification-disabled':
    'A package.json script turns off TLS certificate verification, for example NODE_TLS_REJECT_UNAUTHORIZED=0 or strict-ssl false.',
  'password-hash-in-response': 'A response returns a user record that still holds its password hash.',
  'path-traversal': 'Request data controls a filesystem path without a recognized containment check.',
  'pg-dynamic-query-text': 'Dynamic SQL text reaches the PostgreSQL client without parameter binding.',
  'plaintext-password-storage': 'A password is stored or written without being hashed.',
  'postmessage-missing-origin-check':
    "postMessage targets '*', or a window message listener reads event.data without checking origin or source.",
  'prisma-operator-injection': 'Request data can introduce filter operators into a Prisma `where`.',
  'prisma-raw-unsafe-dynamic': 'Dynamic SQL text reaches an unsafe Prisma raw-query method.',
  'prisma-scope-unverified': 'A Prisma operation lacks the row scope required by the declared policy.',
  'prototype-pollution': 'Request data can supply keys to a write or merge that can modify an object prototype.',
  'python-insecure-deserialization': 'pickle or marshal deserialization of untrusted data can execute arbitrary code.',
  'python-requests-tls-verify-disabled':
    'Calling Python requests with verify=False disables TLS certificate verification.',
  'python-sqlite-unbound-value': 'A Python sqlite3 query inserts a value into SQL text instead of binding it.',
  'python-subprocess-shell-true':
    'subprocess with shell=True or os.system passes input through a shell, risking command injection.',
  'python-unsafe-yaml-load':
    'yaml.load or yaml.load_all without SafeLoader or BaseLoader can construct arbitrary Python objects.',
  'raw-content-disposition-filename': 'Request data is interpolated into a raw Content-Disposition filename parameter.',
  'react-dangerously-set-inner-html': 'dangerouslySetInnerHTML receives HTML that is not a constant or sanitized.',
  'reflected-xss-response': 'An HTML response reflects request data without recognized escaping.',
  'regex-catastrophic-backtracking':
    'A regular expression that can backtrack exponentially or in polynomial time runs on request input.',
  'regex-from-input': 'Request input supplies a regular expression pattern without recognized escaping.',
  'request-selected-executable': 'Request input selects the program at a resolved process-launch API.',
  'rust-command-shell': 'Command::new("sh") or Command::new("bash") spawns a shell and risks command injection.',
  'rust-reqwest-danger-accept-invalid-certs':
    'Calling danger_accept_invalid_certs(true) on a reqwest client disables TLS certificate verification.',
  'rust-unsafe-raw-pointer-deref':
    'A raw pointer dereference in an unsafe block bypasses Rust memory safety guarantees.',
  'secret-compared-non-constant-time':
    'A secret is compared with an operation that can vary in timing with its contents.',
  'secret-in-log': 'A log statement can expose a credential, token, or other secret.',
  'secret-in-url-query': 'A password, token or API key is passed in a URL query string.',
  'sequelize-dynamic-query-text': 'Dynamic SQL text reaches Sequelize without parameter binding.',
  'sequelize-scope-unverified': 'A Sequelize model call lacks the row scope required by the declared policy.',
  'server-action-missing-auth':
    'A Next.js Server Action or a Remix, React Router, or SvelteKit form action changes data without verifying authentication.',
  'sqlite-dynamic-query-text': 'Dynamic SQL text reaches a SQLite client without parameter binding.',
  'ssrf-redirect-bypass':
    'An outbound HTTP request with a dynamic URL does not disable redirects, allowing SSRF allowlist bypasses.',
  'ssrf-request-url': 'Request data controls the destination of a server-side network request.',
  'storage-object-public-acl':
    'A storage call makes a bucket or its objects publicly readable, or turns off a public-access guardrail.',
  'template-autoescape-disabled': 'A template engine is configured to render values without HTML escaping.',
  'template-injection': 'Request data is interpreted as template source rather than a template value.',
  'template-javascript-url':
    'A Vue or Svelte template binds a value at the start of a link, form action or iframe src (javascript: XSS).',
  'template-raw-html-binding': 'A Vue, Svelte or server-side template inserts a dynamic value as raw HTML.',
  'terraform-admin-port-open-to-world':
    'A Terraform firewall rule opens an SSH, RDP or database port to every internet address.',
  'terraform-database-publicly-accessible': 'A Terraform database is reachable from the public internet.',
  'terraform-hardcoded-credential': 'A Terraform provider, resource or module sets a credential to a literal value.',
  'terraform-storage-bucket-public': 'A Terraform storage bucket or container grants anonymous public access.',
  'terraform-storage-encryption-disabled': 'A Terraform resource explicitly turns off encryption at rest.',
  'tls-verification-disabled': 'A TLS client skips certificate or server hostname verification.',
  'trust-boundary-violation': 'Request data is stored in application-wide state that later requests trust.',
  'typeorm-dynamic-query-text': 'A dynamic SQL fragment reaches TypeORM without parameter binding.',
  'typeorm-scope-unverified': 'A TypeORM operation lacks the row scope required by the declared policy.',
  'upload-client-filename': 'A file upload is stored under the original name supplied by the client.',
  'vm-sandbox-escape':
    'Node `vm`, `vm2` or a safe-eval-style package runs dynamic code or an untrusted context, risking host RCE.',
  'vue-v-html-unsanitized': 'A Vue render function binds unsanitized dynamic HTML to innerHTML.',
  'weak-hash': 'A request credential is hashed with MD5 or SHA-1.',
  'weak-password-hash': 'A password is hashed with an algorithm unsuitable for password storage.',
  'web-server-directory-listing':
    'An Nginx or Apache config turns on directory listing (autoindex on or Options Indexes).',
  'web-server-legacy-tls': 'An Nginx or Apache config enables SSLv3, TLSv1 or TLSv1.1.',
  'web-server-version-exposed': 'An Nginx or Apache config explicitly adds the server version to response headers.',
  'webhook-body-without-verification':
    'A signed webhook (Stripe, PayPal, GitHub and others) writes request-body data before visible verification.',
  'xml-external-entities': 'An XML parser allows processing of external entities.',
  'xpath-injection': 'Request data is concatenated into an XPath expression.',
  'zip-slip-extraction': 'An archive entry controls an extraction path without a recognized containment check.',
};

export { descriptionByRule };
