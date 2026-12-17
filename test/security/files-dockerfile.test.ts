import assert from 'node:assert/strict';
import { test } from 'node:test';
import { join } from 'node:path';
import { checkDockerfile, isDockerfile } from '../../lib/security/files/dockerfile.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

const realPassword = 'k3Jf9xQ2mZ7vB5nL';

function rules(text: string, file = 'Dockerfile', lockfileBeside = true) {
  return checkDockerfile(file, text, lockfileBeside).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('Dockerfile names are recognised', () => {
  for (const name of ['Dockerfile', 'prod.Dockerfile', 'Dockerfile.dev', 'api/Dockerfile', 'Dockerfile.prod'])
    assert.ok(isDockerfile(name), name);
  for (const name of ['README.md', 'Dockerfile.md', 'dockerfile.test.ts', 'Dockerfile.dockerignore'])
    assert.ok(!isDockerfile(name), name);
});

test('a Dockerfile with a language suffix is checked only when it starts with FROM or ARG', () => {
  for (const name of ['services/Dockerfile.go', 'Dockerfile.php', 'scripts/dockerfile.py'])
    assert.ok(isDockerfile(name), name);
  const docker = '# syntax=docker/dockerfile:1\n\n# Go service\nFROM golang:1.22\nCOPY .env /app/.env';
  assert.deepEqual(rules(docker, 'services/Dockerfile.go'), [
    'dockerfile-runs-as-root:4',
    'dockerfile-secret-in-build:5',
  ]);
  assert.deepEqual(rules('ARG GO_VERSION=1.22\nFROM golang:${GO_VERSION}', 'Dockerfile.php'), [
    'dockerfile-runs-as-root:2',
  ]);
  const python = 'import os\n\nFROM = "node:22"\ndef build():\n    os.system("docker build .")';
  assert.deepEqual(rules(python, 'scripts/dockerfile.py'), []);
  assert.deepEqual(rules('from pathlib import Path\nprint(Path("Dockerfile"))', 'scripts/dockerfile.py'), []);
});

test('an inherited image user calls for verification and an explicit non-root USER passes', () => {
  assert.deepEqual(rules('FROM node:22\nCMD ["node"]'), ['dockerfile-runs-as-root:1']);
  assert.match(checkDockerfile('Dockerfile', 'FROM company/runtime:1')[0].message, /inherits its user/);
  assert.deepEqual(rules('FROM node:22\nUSER node\nCMD ["node"]'), []);
  assert.deepEqual(rules('FROM node:22\nUSER app:app\nUSER 1000'), []);
});

test('the last USER root is reported on its line', () => {
  assert.deepEqual(rules('FROM node:22\nUSER app\nRUN x\nUSER root'), ['dockerfile-runs-as-root:4']);
  assert.deepEqual(rules('FROM node:22\nUSER 0:0'), ['dockerfile-runs-as-root:2']);
});

test('heredoc bodies are skipped through their exact delimiters, retaining physical instruction lines', () => {
  const doc = [
    'FROM node:22',
    'USER 10001',
    "COPY <<'GUIDE' <<-SECOND /docs/",
    'USER root',
    'GUIDE ',
    'FROM fake',
    'GUIDE',
    'ADD https://example.com/a /a',
    '\tSECOND',
  ];
  assert.deepEqual(rules(doc.join('\r\n')), []);
  assert.deepEqual(rules([...doc, 'USER root'].join('\n')), ['dockerfile-runs-as-root:10']);
  const windowsDoc = [
    '# syntax=docker/dockerfile:1',
    '# escape=`',
    'FROM node:22',
    'USER app',
    'COPY `',
    '<<GUIDE /guide',
    'USER root',
    'GUIDE',
  ];
  assert.deepEqual(rules(windowsDoc.join('\n')), []);
  for (const header of ['RUN <<SCRIPT', "RUN << 'SCRIPT'", 'ADD <<SCRIPT /file', 'ONBUILD COPY <<SCRIPT /file']) {
    assert.deepEqual(rules(['FROM node:22', 'USER app', header, 'USER root', 'SCRIPT'].join('\n')), []);
  }
});

test('literal heredoc-looking arguments leave following instructions visible', () => {
  for (const command of [
    'RUN echo "<<GUIDE"',
    'RUN echo "<<" GUIDE',
    'COPY ["<<GUIDE", "/guide"]',
    'ENV NOTE=<<GUIDE',
  ]) {
    assert.deepEqual(rules(['FROM node:22', 'USER app', command, 'USER root'].join('\n')), [
      'dockerfile-runs-as-root:4',
    ]);
  }
});

test('builder stages may run as root; the final stage inherits a user from a stage it extends', () => {
  const multi = 'FROM node:22 AS build\nRUN npm ci\nFROM node:22-alpine\nUSER node\nCOPY --from=build /a /a';
  assert.deepEqual(rules(multi), []);
  const noUser = 'FROM node:22 AS build\nRUN npm ci\nFROM node:22-alpine\nCOPY --from=build /a /a';
  assert.deepEqual(rules(noUser), ['dockerfile-runs-as-root:3']);
  assert.deepEqual(rules('FROM node:22 AS base\nUSER app\nFROM base\nCMD x'), []);
  assert.deepEqual(rules('FROM node:22 AS base\nFROM base\nCMD x'), ['dockerfile-runs-as-root:2']);
});

test('scratch and non-root base images are not reported as root', () => {
  assert.deepEqual(rules('FROM scratch\nCOPY app /app'), []);
  assert.deepEqual(rules('FROM nginxinc/nginx-unprivileged:1.27\nCOPY a /a'), []);
});

test('base images without a tag or with :latest are reported; tags, digests and stage names are not', () => {
  assert.deepEqual(rules('FROM node\nUSER node'), ['dockerfile-unpinned-base-image:1']);
  assert.deepEqual(rules('FROM node:latest\nUSER node'), ['dockerfile-unpinned-base-image:1']);
  assert.deepEqual(rules('FROM registry.local:5000/team/app\nUSER node'), ['dockerfile-unpinned-base-image:1']);
  assert.deepEqual(rules('FROM node:22.11-alpine\nUSER node'), []);
  assert.deepEqual(rules('FROM node@sha256:0123456789abcdef\nUSER node'), []);
  assert.deepEqual(rules('FROM node:22 AS build\nFROM build\nUSER node'), []);
  assert.deepEqual(rules('ARG BASE=node:22\nFROM ${BASE}\nUSER node'), []);
  assert.deepEqual(rules('FROM --platform=linux/amd64 node:22\nUSER node'), []);
});

test('debug placeholders are advisory only for build arguments outside the final image ancestry', () => {
  const reason = (assignment: string, base: string) => {
    const text = ['FROM node:22 AS build', assignment, 'FROM ' + base, 'USER node'].join('\n');
    const finding = checkDockerfile('Dockerfile', text).find(({ ruleId }) => ruleId === 'dockerfile-secret-in-build');
    assert.ok(finding);
    return finding.contextualReason;
  };
  assert.match(reason('ARG SECRET_KEY=cafebabe', 'node:22') ?? '', /debug placeholder/);
  assert.equal(reason('ARG SECRET_KEY=cafebabe', 'build'), undefined);
  assert.equal(reason('ARG SECRET_KEY=cafebabe', '${BASE}'), undefined);
  assert.equal(reason('ARG SECRET_KEY=cafebabe01', 'node:22'), undefined);
  assert.equal(reason('ENV SECRET_KEY=cafebabe', 'node:22'), undefined);
});

test('ARG and ENV with a literal secret default are reported without the value', () => {
  const text = [
    'FROM node:22',
    `ARG NPM_TOKEN=${realPassword}`,
    `ENV JWT_SECRET=${realPassword} NODE_ENV=production`,
    `ENV DB_PASSWORD ${realPassword}`,
    'ARG API_KEY',
    'ARG SECRET_KEY=changeme',
    'ENV TOKEN_TTL=86400',
    'USER node',
  ].join('\n');
  const findings = checkDockerfile('Dockerfile', text);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => `${ruleId}:${line}`),
    ['dockerfile-secret-in-build:2', 'dockerfile-secret-in-build:3', 'dockerfile-secret-in-build:4'],
  );
  assert.ok(!JSON.stringify(findings).includes(realPassword));
});

test('COPY of an env file or private key is reported; templates and stage copies are not', () => {
  const text = [
    'FROM node:22',
    'COPY .env /app/.env',
    'COPY --chown=node id_rsa /root/.ssh/',
    'COPY certs/server-key.pem /etc/ssl/',
    'COPY .env.example /app/',
    'COPY ca.pem /etc/ssl/',
    'COPY --from=build /app/.env /app/',
    'USER node',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'dockerfile-secret-in-build:2',
    'dockerfile-secret-in-build:3',
    'dockerfile-secret-in-build:4',
  ]);
  const publicKeys = [
    'FROM node:22',
    'COPY jwt-public-key.pem /app/',
    'COPY pubkey.pem /app/',
    'COPY server.key /app/',
    'COPY id_rsa /root/.ssh/',
    'USER node',
  ].join('\n');
  assert.deepEqual(rules(publicKeys), ['dockerfile-secret-in-build:4', 'dockerfile-secret-in-build:5']);
  const privateKeys = [
    'FROM node:22',
    'COPY ca-key.pem /certs/',
    'COPY server-cert-key.pem /certs/',
    'COPY pubsub-sa-key.pem /certs/',
    'COPY public-key-private.pem /certs/',
    'USER node',
  ].join('\n');
  assert.deepEqual(rules(privateKeys), [
    'dockerfile-secret-in-build:2',
    'dockerfile-secret-in-build:3',
    'dockerfile-secret-in-build:4',
    'dockerfile-secret-in-build:5',
  ]);
});

test('empty and comment lines inside a continuation do not end the instruction', () => {
  const text = (separator: string) =>
    `FROM node:22\nENV A=1 \\\n${separator}\n    API_TOKEN=${realPassword}\nUSER node\nCMD node \\\n`;
  for (const separator of ['', '# note'])
    assert.deepEqual(rules(text(separator)), ['dockerfile-secret-in-build:2'], separator);
});

test('ADD of a remote URL is reported unless it has a checksum', () => {
  assert.deepEqual(rules('FROM node:22\nUSER node\nADD ["https://example.com/a.tgz", "/a/"]'), [
    'dockerfile-add-remote-url:3',
  ]);
  assert.deepEqual(
    rules('FROM node:22\nUSER node\nADD --checksum=sha256:abc ["https://example.com/a.tgz", "/a/"]'),
    [],
  );
  assert.deepEqual(rules('FROM node:22\nUSER node\nADD ["a.tgz", "https://example.com/"]'), []);
  assert.deepEqual(rules('FROM node:22\nUSER node\nADD https://example.com/a.tgz /a/'), [
    'dockerfile-add-remote-url:3',
  ]);
  assert.deepEqual(rules('FROM node:22\nUSER node\nADD --checksum=sha256:abc https://example.com/a.tgz /a/'), []);
  assert.deepEqual(rules('FROM node:22\nUSER node\nADD a.tgz /a/'), []);
});

test('continuation lines form one instruction and comments are ignored', () => {
  const text =
    'FROM node:22\n# ENV JWT_SECRET=abcdefghijklmnop\nENV A=1 \\\n  JWT_SECRET=' + realPassword + '\nUSER node';
  assert.deepEqual(rules(text), ['dockerfile-secret-in-build:3']);
});

test('development and test Dockerfiles are contextual', () => {
  const [finding] = checkDockerfile('Dockerfile.dev', 'FROM node:22');
  assert.equal(finding.contextualReason, 'Development or test image.');
  assert.equal(checkDockerfile('Dockerfile', 'FROM node:22\nCMD ["node"]')[0].contextualReason, undefined);
});

test('Dockerfiles in test, e2e, devcontainer or fake folders are contextual; a dev-named folder is not', () => {
  for (const folder of [
    'packages/e2e-auth-server',
    'backend-go/docker-test',
    '.devcontainer',
    'docker/fake-upgrades',
  ]) {
    const [finding] = checkDockerfile(`${folder}/Dockerfile`, 'FROM node:22\nCMD ["node"]');
    assert.equal(finding.contextualReason, 'Development or test image.', folder);
  }
  const [gateway] = checkDockerfile('docker/dev-gateway/Dockerfile', 'FROM caddy:2\nEXPOSE 80');
  assert.equal(gateway.ruleId, 'dockerfile-runs-as-root');
  assert.equal(gateway.contextualReason, undefined);
});

test('a toolchain Dockerfile is contextual', () => {
  const [finding] = checkDockerfile('backend/Dockerfile.fips-toolchain', 'FROM node:22\nCMD ["node"]');
  assert.equal(finding.contextualReason, 'Development or test image.');
});

test('an image with no start command is still reported at default level', () => {
  const [finding] = checkDockerfile('Dockerfile', 'FROM node:22\nRUN yarn build');
  assert.equal(finding.contextualReason, undefined);
});

test('a ci folder Dockerfile is not treated as development', () => {
  assert.equal(checkDockerfile('ci/Dockerfile', 'FROM node:22')[0].contextualReason, undefined);
});

test('npm install after the lockfile is copied is reported; npm ci, package installs and no lockfile pass', () => {
  const stage = (copy: string, run: string) => `FROM node:22.11-alpine\nWORKDIR /app\n${copy}\n${run}\nUSER node`;
  for (const copy of [
    'COPY package.json package-lock.json ./',
    'COPY package*.json ./',
    'COPY ["package.json", "npm-shrinkwrap.json", "./"]',
  ]) {
    assert.deepEqual(rules(stage(copy, 'RUN npm install')), ['dockerfile-npm-install:4'], copy);
  }
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm i --omit=dev && npm cache clean --force')), [
    'dockerfile-npm-install:4',
  ]);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN --mount=type=cache,target=/root/.npm npm install')), [
    'dockerfile-npm-install:4',
  ]);
  const bindMount =
    'FROM node:22.11\nRUN --mount=type=bind,source=package-lock.json,target=package-lock.json \\\n  npm install\nUSER node';
  assert.deepEqual(rules(bindMount), ['dockerfile-npm-install:2']);

  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN ["npm", "install", "--omit=dev"]')), [
    'dockerfile-npm-install:4',
  ]);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN ["npm", "install", "left-pad"]')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm install --package-lock-only')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm install # production deps')), [
    'dockerfile-npm-install:4',
  ]);
  const heredoc = stage('COPY package*.json ./', 'RUN <<EOF\nset -e\nnpm install\nEOF');
  assert.deepEqual(rules(heredoc), ['dockerfile-npm-install:6']);
  const pythonHeredoc = stage('COPY package*.json ./', 'RUN python3 <<EOF\nnpm install\nEOF');
  assert.deepEqual(rules(pythonHeredoc), []);
  const copiedHeredoc = stage('COPY package*.json ./', 'COPY <<EOF /app/setup.sh\nnpm install\nEOF');
  assert.deepEqual(rules(copiedHeredoc), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm ci --omit=dev')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm install -g pnpm@9 && pnpm install')), []);
  assert.deepEqual(rules(stage('COPY package.json ./', 'RUN npm install')), []);
  assert.deepEqual(rules(stage('COPY . .', 'RUN npm install')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm init -y && npm run build')), []);
  const otherStage =
    'FROM node:22.11 AS deps\nCOPY package*.json ./\nRUN npm ci\nFROM node:22.11\nRUN npm install\nUSER node';
  assert.deepEqual(rules(otherStage), []);
  const derivedStage =
    'FROM node:22.11 AS deps\nCOPY package*.json ./\nRUN npm ci\nFROM deps AS build\nRUN npm install\nFROM build\nRUN npm i\nUSER node';
  assert.deepEqual(rules(derivedStage), ['dockerfile-npm-install:5', 'dockerfile-npm-install:7']);
});

test('npm install counts the package*.json glob only with a lockfile beside the Dockerfile and honours no-lockfile flags', () => {
  const stage = (copy: string, run: string) => `FROM node:22.11-alpine\nWORKDIR /app\n${copy}\n${run}\nUSER node`;
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm install'), 'Dockerfile', false), []);
  assert.deepEqual(rules(stage('COPY package-lock.json package.json ./', 'RUN npm install'), 'Dockerfile', false), [
    'dockerfile-npm-install:4',
  ]);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm install --no-package-lock')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN npm i --omit=dev --package-lock=false')), []);
  assert.deepEqual(rules(stage('COPY package*.json ./', 'RUN NODE_ENV=production CI=1 npm install --omit=dev')), [
    'dockerfile-npm-install:4',
  ]);
  const [finding] = checkDockerfile('Dockerfile', stage('COPY package*.json ./', 'RUN npm install'), true);
  assert.match(finding.message, /When package\.json and the lockfile disagree/);
});

test('the lockfile beside the Dockerfile is read from disk by default', (context) => {
  const text = 'FROM node:22.11\nCOPY package*.json ./\nRUN npm install\nUSER node';
  const bare = tempProject(context, { 'package.json': '{}' });
  assert.deepEqual(checkDockerfile(join(bare, 'Dockerfile'), text), []);
  const root = tempProject(context, { 'package.json': '{}', 'package-lock.json': '{}' });
  assert.equal(checkDockerfile(join(root, 'Dockerfile'), text).length, 1);
  // The glob matches package-lock.json but never npm-shrinkwrap.json.
  const shrinkwrap = tempProject(context, { 'package.json': '{}', 'npm-shrinkwrap.json': '{}' });
  assert.deepEqual(checkDockerfile(join(shrinkwrap, 'Dockerfile'), text), []);
});

test('npm install after a background job, behind a quoted hash or across heredoc continuations is reported', () => {
  const stage = (run: string) => `FROM node:22.11-alpine\nWORKDIR /app\nCOPY package*.json ./\n${run}\nUSER node`;
  assert.deepEqual(rules(stage('RUN sleep 1 & npm install')), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage(`RUN echo "# deps" && npm install`)), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage(`RUN echo '#' ; npm i # cached`)), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage(`RUN echo "skip # npm install" && echo done`)), []);
  assert.deepEqual(rules(stage('RUN npm install --package-lock-only && npm install')), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage('RUN npm install --package-lock-only && npm ci')), []);
  assert.deepEqual(rules(stage('RUN npm --prefix /app install')), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage('RUN npm --loglevel=warn --no-audit i --omit=dev')), ['dockerfile-npm-install:4']);
  assert.deepEqual(rules(stage('RUN npm --prefix /app install left-pad')), []);
  assert.deepEqual(rules(stage('RUN npm --prefix /app ci')), []);
  const continued = stage('RUN <<EOF\nnpm install \\\n  --omit=dev\nEOF');
  assert.deepEqual(rules(continued), ['dockerfile-npm-install:5']);
  const continuedPackage = stage('RUN <<EOF\nnpm install \\\n  left-pad\nEOF');
  assert.deepEqual(rules(continuedPackage), []);
});

test('no-lockfile options before or after the npm subcommand pass', () => {
  const stage = (run: string) => `FROM node:22.11-alpine\nWORKDIR /app\nCOPY package*.json ./\n${run}\nUSER node`;
  for (const run of [
    'RUN npm --package-lock=false install',
    'RUN npm --no-package-lock install',
    'RUN npm --no-package-lock --prefix /app i --omit=dev',
    'RUN npm install --package-lock=false',
    'RUN npm install --no-package-lock',
    'RUN sh -c "npm --no-package-lock install"',
  ])
    assert.deepEqual(rules(stage(run)), [], run);
  assert.deepEqual(rules(stage('RUN npm --package-lock=false install && npm install')), ['dockerfile-npm-install:4']);
});

test('npm install in shell blocks, after negation, quoted assignments, sh -c or value options is reported', () => {
  const stage = (run: string) => `FROM node:22.11-alpine\nWORKDIR /app\nCOPY package*.json ./\n${run}\nUSER node`;
  for (const run of [
    'RUN if [ -f package-lock.json ]; then npm install; fi',
    'RUN for dir in a b; do npm install; done',
    'RUN if [ -n "$CI" ]; then npm ci; else npm install; fi',
    'RUN ! npm install || true',
    'RUN NODE_OPTIONS="--max-old-space-size=4096 --trace-warnings" npm install',
    `RUN sh -c "npm install"`,
    `RUN /bin/bash -c 'npm install --omit=dev'`,
    'RUN ["sh", "-c", "npm install"]',
    'RUN npm install --registry https://registry.npmmirror.com',
    'RUN npm install --omit dev --no-audit',
    'RUN npm install --tag next',
    'RUN if ! npm install; then exit 1; fi',
    'RUN if npm install; then echo ok; fi',
    `RUN ash -c 'npm install'`,
    'RUN ["/bin/sh", "-c", "npm install --omit=dev", "installer"]',
    'RUN ["sh", "-c", "npm install", "installer"]',
    'RUN FOO="text --no-package-lock" npm install',
    'RUN sh -c "cd /app && npm install"',
    'RUN bash -lc "npm install"',
    'RUN sh -ec "npm install"',
    'RUN ["bash", "-lc", "npm install"]',
    'RUN zsh -c "npm install"',
    'RUN npm install > /dev/null',
    'RUN npm install 2>&1 | tee install.log',
  ])
    assert.deepEqual(rules(stage(run)), ['dockerfile-npm-install:4'], run);
  for (const run of [
    'RUN if [ -n "$CI" ]; then npm ci; fi',
    'RUN sh -c "npm install left-pad"',
    'RUN ["sh", "-c", "npm ci"]',
    'RUN npm install --registry https://registry.npmmirror.com left-pad',
    'RUN echo "then npm install"',
    'RUN npm install "left-pad"',
    `RUN npm install 'left-pad' --omit=dev`,
    `RUN echo 'sh -c "npm install"'`,
    'RUN echo "To start: cd app && npm install"',
    'RUN echo "first; npm install"',
    `RUN echo 'cd app && npm install && npm start'`,
  ])
    assert.deepEqual(rules(stage(run)), [], run);
});

test('npm install in the else branch of a package-lock.json test is a contextual fallback', () => {
  const contextual = (run: string) =>
    checkDockerfile('Dockerfile', `FROM node:22.11\nCOPY package*.json ./\n${run}\nUSER node`, true).map(
      ({ ruleId, line, contextualReason }) => `${ruleId}:${line}:${contextualReason ? 'contextual' : 'normal'}`,
    );
  assert.deepEqual(contextual('RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi'), [
    'dockerfile-npm-install:3:contextual',
  ]);
  assert.deepEqual(contextual('RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi && npm install'), [
    'dockerfile-npm-install:3:normal',
  ]);
  assert.deepEqual(contextual('RUN if [ -n "$CI" ]; then npm ci; else npm install; fi'), [
    'dockerfile-npm-install:3:normal',
  ]);
});

test('long RUN commands do not make the npm install scan quadratic', () => {
  const scan = (command: string) =>
    checkDockerfile('Dockerfile', `FROM node:22.11\nCOPY package*.json ./\nRUN ${command}\nUSER node`, true);
  for (const [label, prefix, unit] of [
    ['quoted assignments', '', 'A="x y" '],
    ['assignment chains', 'x', ';A='],
    ['option chains', '', 'npm -x('],
    ['escaped quotes', '"', '\\"'],
  ]) {
    assertLinearTime((scale) => {
      scan(`${prefix}${unit.repeat(20_000 * scale)}`);
    }, label);
  }
});

test('a final stage selected by a build-argument name is root only when a candidate stage is', () => {
  const stages = ['FROM node:22 AS base', 'USER node', 'FROM base AS release-viewer', 'FROM base AS release-builder'];
  assert.deepEqual(rules([...stages, 'ARG SCOPE', 'FROM release-${SCOPE} AS release'].join('\n')), []);
  const withRootStage = [...stages, 'FROM node:22 AS release-worker', 'FROM release-${SCOPE} AS release'];
  assert.deepEqual(rules(withRootStage.join('\n')), ['dockerfile-runs-as-root:6']);
  assert.deepEqual(rules('FROM ${BASE} AS release\nCMD x'), ['dockerfile-runs-as-root:1']);
});

test('official privilege-dropping and Gitpod base images are contextual, other inherited users are not', () => {
  for (const image of ['postgres:14', 'gitpod/workspace-postgres:1']) {
    const [finding] = checkDockerfile('Dockerfile', `FROM ${image}\nCMD x`);
    assert.equal(finding.ruleId, 'dockerfile-runs-as-root', image);
    assert.ok(finding.contextualReason, image);
  }
  // The nginx master process stays root, so only nginx-unprivileged avoids the finding.
  for (const image of ['caddy:2', 'nginx:alpine']) {
    const [finding] = checkDockerfile('Dockerfile', `FROM ${image}\nCMD x`);
    assert.equal(finding.contextualReason, undefined, image);
  }
});

test('a final USER root with gosu and an ENTRYPOINT is contextual, without them it is not', () => {
  const dropping = 'FROM node:22\nRUN apt install -y gosu\nUSER root\nENTRYPOINT ["/entry.sh"]';
  assert.ok(checkDockerfile('Dockerfile', dropping)[0].contextualReason);
  const plain = 'FROM node:22\nUSER root\nENTRYPOINT ["/entry.sh"]';
  assert.equal(checkDockerfile('Dockerfile', plain)[0].contextualReason, undefined);
});

test('a final stage named only by a build argument resolves its default instead of matching every stage', () => {
  const build = ['FROM node:20 AS build', 'USER node'];
  const external = [...build, 'ARG RUNTIME=node:20-slim', 'FROM ${RUNTIME}', 'CMD x'];
  assert.deepEqual(rules(external.join('\n')), ['dockerfile-runs-as-root:4']);
  const unresolved = [...build, 'ARG RUNTIME', 'FROM ${RUNTIME}', 'CMD x'];
  assert.deepEqual(rules(unresolved.join('\n')), ['dockerfile-runs-as-root:4']);
  const ownStage = ['ARG RUNTIME=build', ...build, 'FROM ${RUNTIME}', 'CMD x'];
  assert.deepEqual(rules(ownStage.join('\n')), []);
});
