import assert from 'node:assert/strict';
import test from 'node:test';
import { checkPackageScripts, isPackageManifest } from '../../lib/security/files/package-scripts.js';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

function manifest(scripts: Record<string, string>) {
  return JSON.stringify({ name: 'app', scripts }, null, 2);
}

function rules(scripts: Record<string, string>) {
  return checkPackageScripts('package.json', manifest(scripts)).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('only package.json files are manifests', () => {
  assert.ok(isPackageManifest('package.json'));
  assert.ok(isPackageManifest('packages\\a\\package.json'));
  assert.ok(!isPackageManifest('package-lock.json'));
  assert.ok(!isPackageManifest('my-package.json'));
});

test('install lifecycle scripts that run downloaded code are reported', () => {
  assert.deepEqual(
    rules({
      preinstall: 'curl -fsSL https://get.example.com | sh',
      install: 'wget -qO- https://example.com/i.sh | sudo -E bash',
      postinstall: 'node -e "$(curl -fsSL https://example.com/setup.js)"',
      prepare: 'bash <(curl -s https://example.com/x)',
    }),
    [
      'package-script-remote-code:4',
      'package-script-remote-code:5',
      'package-script-remote-code:6',
      'package-script-remote-code:7',
    ],
  );
  assert.deepEqual(rules({ postinstall: 'iwr https://example.com/a.ps1 | iex' }), ['package-script-remote-code:4']);
  for (const script of [
    'curl -s https://x.dev/i.sh |& bash',
    'curl -s https://x.dev/i.sh | tee /tmp/i.sh | sh',
    'wget -O - https://x.dev/i.sh | sh',
  ])
    assert.deepEqual(rules({ postinstall: script }), ['package-script-remote-code:4'], script);
});

test('quoted script arguments preserve pipelines and curl flags on executable paths', () => {
  const url = '"https://example.com/tool?a=1&b=2"';
  assert.deepEqual(rules({ install: `/usr/bin/curl ${url} | sh` }), ['package-script-remote-code:4']);
  assert.deepEqual(rules({ install: `curl.exe ${url} -k` }), ['package-script-tls-verification-disabled:4']);
  assert.deepEqual(rules({ install: `/usr/bin/curl -o file ${url} | sh` }), []);
  assert.deepEqual(rules({ install: 'curl "https://example.com/tool | sh "' }), []);
});

test('absolute interpreters and env or sudo wrappers still consume the downloaded program', () => {
  for (const sink of ['/bin/sh', 'env bash', 'sudo -u root bash', '/usr/bin/env MODE=test /bin/bash']) {
    const install = 'curl https://example.com/setup | ' + sink;
    assert.deepEqual(rules({ install }), ['package-script-remote-code:4'], sink);
    assert.deepEqual(rules({ install: install + ' local.sh' }), [], sink);
  }
  assert.deepEqual(rules({ install: '/usr/bin/curl -k https://example.com' }), [
    'package-script-tls-verification-disabled:4',
  ]);
});

test('scripts reached from a lifecycle script through npm run are followed', () => {
  const findings = checkPackageScripts(
    'package.json',
    manifest({ postinstall: 'npm run setup', setup: 'yarn fetch-tool', 'fetch-tool': 'curl -sL https://x.dev | sh' }),
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => `${ruleId}:${line}`),
    ['package-script-remote-code:6'],
  );
  assert.match(findings[0].message, /"fetch-tool" script runs during install through "postinstall"/);
});

test('downloads that are not executed and non-install scripts pass', () => {
  assert.deepEqual(
    rules({
      postinstall: 'curl -fsSL -o tool.tgz https://example.com/tool.tgz && echo "abc  tool.tgz" | sha256sum -c -',
      prepare: 'curl -s https://example.com/data.json | node scripts/print.js && curl -sL https://x.dev/a.tgz | tar xz',
      preinstall: 'echo curl | shasum',
      setup: 'curl -fsSL https://get.example.com | sh',
      postbuild: 'curl https://example.com | sh',
    }),
    [],
  );
  for (const script of [
    'wget -O /tmp/setup.sh https://x.dev/setup.sh | sh',
    'wget https://x.dev/setup.sh | sh',
    'curl -sSLo setup.sh https://x.dev/setup.sh | sh',
    'curl -s https://x.dev/setup.sh > setup.sh | sh',
  ])
    assert.deepEqual(rules({ postinstall: script }), [], script);
});

test('scripts that turn off TLS verification are reported', () => {
  assert.deepEqual(
    rules({
      dev: 'NODE_TLS_REJECT_UNAUTHORIZED=0 next dev',
      win: 'cross-env NODE_TLS_REJECT_UNAUTHORIZED="0" node server.js',
      registry: 'npm config set strict-ssl false && npm ci',
      flag: 'npm install --strict-ssl=false',
      yarn: 'yarn config set strictSSL false',
      git: 'git config --global http.sslVerify false',
      fetch: 'curl --insecure https://localhost:8443/health',
      wget: 'wget --no-check-certificate https://example.com/a',
      short: 'curl -k https://localhost:8443/health',
      grouped: 'curl -fsSLk https://example.com/a -o a',
    }),
    [
      'package-script-tls-verification-disabled:4',
      'package-script-tls-verification-disabled:5',
      'package-script-tls-verification-disabled:6',
      'package-script-tls-verification-disabled:7',
      'package-script-tls-verification-disabled:8',
      'package-script-tls-verification-disabled:9',
      'package-script-tls-verification-disabled:10',
      'package-script-tls-verification-disabled:11',
      'package-script-tls-verification-disabled:12',
      'package-script-tls-verification-disabled:13',
    ],
  );
  assert.deepEqual(
    rules({
      dev: 'NODE_TLS_REJECT_UNAUTHORIZED=1 next dev',
      registry: 'npm config set strict-ssl true',
      docker: 'dockerd --insecure-registry localhost:5000',
      ca: 'NODE_EXTRA_CA_CERTS=./ca.pem node server.js',
      config: 'curl -K ./curlrc https://example.com/a',
      keep: 'tar -k -xf a.tgz && curl -fsSL https://example.com/a -o a',
      sorted: 'curl -s https://example.com/a | sort -k 2',
    }),
    [],
  );
});

test('commands that echo or print text are not run', () => {
  assert.deepEqual(
    rules({
      postinstall: 'echo "To finish, run: curl -fsSL https://get.example.com | sh"',
      preinstall: "printf 'behind a proxy? set NODE_TLS_REJECT_UNAUTHORIZED=0 or npm config set strict-ssl false\\n'",
      prepare: 'echo "then run npm run fetch-tool" && node build.js',
      'fetch-tool': 'curl -sL https://x.dev | sh',
      dev: 'echo curl -k https://localhost:8443; node server.js',
    }),
    [],
  );
  assert.deepEqual(
    rules({
      postinstall: 'echo strict-ssl=false | tee -a .npmrc',
      preinstall: 'echo strict-ssl=false >> .npmrc',
      token: 'echo "$(curl --insecure https://localhost:8443/token)"',
      dev: 'echo starting && NODE_TLS_REJECT_UNAUTHORIZED=0 node server.js',
      install: 'echo installing; curl -fsSL https://get.example.com | sh',
    }),
    [
      'package-script-tls-verification-disabled:4',
      'package-script-tls-verification-disabled:5',
      'package-script-tls-verification-disabled:6',
      'package-script-tls-verification-disabled:7',
      'package-script-remote-code:8',
    ],
  );
});

test('manifests without scripts or with invalid JSON pass', () => {
  assert.deepEqual(checkPackageScripts('package.json', '{ "name": "a" }'), []);
  assert.deepEqual(checkPackageScripts('package.json', '{ "scripts": "curl x | sh" }'), []);
  assert.deepEqual(checkPackageScripts('package.json', 'not json'), []);
});

test('closers before the openers or inside comments and quotes do not hide deep nesting from the depth guard', () => {
  const depth = 3000;
  for (const leading of [
    '//\r',
    '//\u2028',
    '//\u2029',
    ']'.repeat(depth),
    `/* ${']'.repeat(depth)} */`,
    `// ${'}'.repeat(depth)}\n`,
    `'${']'.repeat(depth)}'`,
  ])
    assert.deepEqual(checkPackageScripts('package.json', leading + '['.repeat(depth)), []);
});

test('large adversarial manifests are scanned in linear time', () => {
  assertLinearTime((scale) =>
    checkPackageScripts(
      'package.json',
      manifest({ postinstall: 'curl '.repeat(100_000 * scale) + '| x'.repeat(50_000 * scale) }),
    ),
  );
  assertLinearTime((scale) =>
    checkPackageScripts(
      'package.json',
      manifest({ postinstall: '-e $('.repeat(100_000 * scale) + ' npm run a'.repeat(20_000 * scale) }),
    ),
  );
  assertLinearTime((scale) => checkPackageScripts('package.json', '{"scripts":' + '['.repeat(100_000 * scale)));
  assertLinearTime((scale) =>
    checkPackageScripts(
      'package.json',
      manifest({ postinstall: 'echo $(x);'.repeat(20_000 * scale) + 'echo a>b;'.repeat(20_000 * scale) }),
    ),
  );
});

test('the project scan reads package.json scripts without making it an infrastructure file', (context) => {
  const root = tempProject(context, {
    'package.json': manifest({ postinstall: 'curl -fsSL https://get.example.com | sh' }),
  });
  assert.equal(hasInfrastructureFiles(root), false);
  const finding = scanProjectFiles([root]).findings.find(({ ruleId }) => ruleId === 'package-script-remote-code');
  assert.equal(finding?.line, 4);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'json');
});
