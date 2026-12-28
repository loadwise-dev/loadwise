// Rule id -> [code, note] for the project-file rules. These show env, Dockerfile and compose text,
// not TypeScript.
import type { RuleExamples } from '../../../../security/types/rule-example.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const examples: RuleExamples = {
  'azure-pipelines-script-injection': [
    '- bash: echo "$BRANCH"\n  env:\n    BRANCH: $(Build.SourceBranchName)',
    'Map the value to an environment variable with env: so the shell reads it as data instead of script text.',
  ],
  'bitbucket-pipelines-script-injection': [
    'script:\n  - ./deploy.sh "$BITBUCKET_BRANCH"',
    'Pass the branch name as an argument instead of building eval or sh -c text from it.',
  ],
  'bitbucket-pipelines-unpinned-image': [
    'image: node:22.11-alpine',
    'Pin a version tag, or an image digest for fully reproducible builds.',
  ],
  'circleci-script-injection': [
    '- run:\n    environment:\n      BRANCH: << pipeline.git.branch >>\n    command: echo "$BRANCH"',
    'Set the value under environment: and read the variable, so the shell treats it as data.',
  ],
  'circleci-unpinned-image': [
    'docker:\n  - image: cimg/node:22.11',
    'Pin a version tag, or an image digest for fully reproducible builds.',
  ],
  'circleci-unpinned-orb': [
    'orbs:\n  slack: example/slack@4.13.3',
    'Pin a full released version; published orb versions do not change.',
  ],
  'committed-secret': [
    '# .gitignore\n.env\n# keep .env.example with placeholders only',
    'Remove the file from git, rotate the exposed credential and load the real value from the environment or a secret manager.',
  ],
  'compose-hardcoded-secret': [
    'environment:\n  - JWT_SECRET=${JWT_SECRET}',
    'Substitute the value from the shell or an env file that is not committed, or use a compose secret.',
  ],
  'config-cors-credentials-any-origin': [
    'add_header Access-Control-Allow-Origin https://app.example.com always;\nadd_header Access-Control-Allow-Credentials true always;',
    'Allow credentials only for listed origins; use a map over $http_origin when there are several.',
  ],
  'config-unsafe-security-header': [
    'add_header X-Frame-Options DENY always;\nadd_header Content-Security-Policy "script-src \'self\'" always;',
    "Use DENY or SAMEORIGIN for framing and keep 'unsafe-eval' out of script-src.",
  ],
  'dockerfile-add-remote-url': [
    'RUN curl -fsSL -o app.tgz https://example.com/app.tgz \\\n && echo "<sha256>  app.tgz" | sha256sum -c -',
    'Download with curl and verify a checksum, or COPY a file you vendored.',
  ],
  'dockerfile-npm-install': [
    'COPY package.json package-lock.json ./\nRUN npm ci',
    'npm ci installs exactly the lockfile versions and fails when package.json and the lockfile disagree.',
  ],
  'dockerfile-runs-as-root': [
    'RUN adduser --system app\nUSER app',
    'Create or reuse a non-root account in the final stage and switch to it with USER.',
  ],
  'dockerfile-secret-in-build': [
    'RUN --mount=type=secret,id=npm_token \\\n  NPM_TOKEN=$(cat /run/secrets/npm_token) npm ci',
    'Use a build secret mount instead of ARG, ENV or COPY, so the value never reaches an image layer.',
  ],
  'dockerfile-unpinned-base-image': [
    'FROM node:22.11-alpine',
    'Pin a version tag, or an image digest for fully reproducible builds.',
  ],
  'github-actions-pull-request-target-checkout': [
    'on: pull_request\nsteps:\n  - uses: actions/checkout@<sha>',
    'Build untrusted pull request code in a pull_request workflow, which gets a read-only token and no secrets.',
  ],
  'github-actions-script-injection': [
    'env:\n  TITLE: ${{ github.event.issue.title }}\nrun: echo "$TITLE"',
    'Pass event text through env: so the shell reads it as data instead of expanding it into the script.',
  ],
  'github-actions-unpinned-action': [
    '- uses: owner/action@0123456789abcdef0123456789abcdef01234567 # v2.1.0',
    'Pin the full commit SHA and keep the release in a comment so Dependabot or Renovate can update it.',
  ],
  'gitlab-ci-script-injection': [
    'script:\n  - python3 -c \'import os; print(os.environ["CI_COMMIT_TITLE"])\'',
    'Read the value from the environment inside the code, or pass it as an argument, instead of pasting it into eval or -c text.',
  ],
  'gitlab-ci-unpinned-image': [
    'image: node:22.11-alpine',
    'Pin a version tag, or an image digest for fully reproducible builds.',
  ],
  'gitlab-ci-unpinned-include': [
    'include:\n  - project: my-group/ci-templates\n    ref: 0123456789abcdef0123456789abcdef01234567\n    file: /build.yml',
    'Pin ref: to a commit SHA or a protected tag, and give remote includes an integrity: hash.',
  ],
  'hosting-redirect-external-wildcard': [
    '{ "source": "/docs/:path*", "destination": "https://docs.example.com/:path*" }',
    'Keep the destination host fixed and let only the path come from the request.',
  ],
  'jenkinsfile-credential-interpolation': [
    "withCredentials([string(credentialsId: 'api-token', variable: 'TOKEN')]) {\n  sh 'curl -H \"Authorization: Bearer $TOKEN\" https://api.example.com'\n}",
    'Single quotes let the shell read the secret from the environment, so it never appears in the step arguments.',
  ],
  'jenkinsfile-script-injection': [
    'sh \'git checkout "$BRANCH_NAME"\'',
    'Single quotes pass the value to the shell as an environment variable instead of splicing it into the script.',
  ],
  'kubernetes-privileged-container': [
    'securityContext:\n  privileged: false',
    'Review the capabilities the workload actually needs before changing its security context.',
  ],
  'nginx-proxy-pass-request-host': [
    'location /api/ {\n  proxy_pass http://api_upstream;\n  proxy_set_header Host $host;\n}',
    'Proxy to a named upstream or a fixed host; pass the client Host as a header if the backend needs it.',
  ],
  'package-script-remote-code': [
    '"postinstall": "node scripts/install-binary.js"',
    'Vendor the downloaded file, or download it in a script that verifies a pinned checksum before running it.',
  ],
  'package-script-tls-verification-disabled': [
    '"build": "NODE_EXTRA_CA_CERTS=./certs/corp-ca.pem next build"',
    'Trust the extra certificate authority instead of turning verification off.',
  ],
  'template-javascript-url': [
    '<a :href="safeUrl(link)">Open</a>',
    'Bind only URLs whose scheme you checked, for example with new URL(link, location.origin).protocol === "https:".',
  ],
  'template-raw-html-binding': [
    '<div>{{ preview }}</div>',
    'Use escaped interpolation for text, with {{ preview }} in Vue or {preview} in Svelte. Review the source and sanitization when rich content is required.',
  ],
  'terraform-admin-port-open-to-world': [
    'ingress {\n  from_port   = 22\n  to_port     = 22\n  protocol    = "tcp"\n  cidr_blocks = [var.admin_cidr]\n}',
    'Limit the source to known networks, or reach the host through a bastion, VPN or session manager.',
  ],
  'terraform-database-publicly-accessible': [
    'resource "aws_db_instance" "main" {\n  publicly_accessible  = false\n  db_subnet_group_name = aws_db_subnet_group.private.name\n}',
    'Keep the database on private subnets and connect from the application network.',
  ],
  'terraform-hardcoded-credential': [
    'resource "aws_db_instance" "main" {\n  password = var.db_password\n}',
    'Pass the value in through a sensitive variable, the environment or a secret manager, and rotate the committed one.',
  ],
  'terraform-storage-bucket-public': [
    'resource "aws_s3_bucket_public_access_block" "assets" {\n  block_public_acls       = true\n  block_public_policy     = true\n  ignore_public_acls      = true\n  restrict_public_buckets = true\n}',
    'Keep the bucket private and serve public files through a CDN origin access control or signed URLs.',
  ],
  'terraform-storage-encryption-disabled': [
    'resource "aws_ebs_volume" "data" {\n  encrypted = true\n}',
    'Turn encryption on; a customer-managed KMS key adds key rotation and access control.',
  ],
  'web-server-directory-listing': [
    'location /files/ {\n  autoindex off;\n}',
    'Serve an index page or return 403 for folders that are not meant to be browsed.',
  ],
  'web-server-legacy-tls': ['ssl_protocols TLSv1.2 TLSv1.3;', 'Allow only TLS 1.2 and 1.3.'],
  'web-server-version-exposed': ['server_tokens off;', 'Hide the version; in Apache use ServerTokens Prod.'],
};

export default examples;
