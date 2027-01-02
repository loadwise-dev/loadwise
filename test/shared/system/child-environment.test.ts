import assert from 'node:assert/strict';
import test from 'node:test';
import {
  childEnvironment,
  cliEnvironment,
  engineEnvironment,
  networkEnvironment,
} from '../../../lib/shared/system/child-environment.js';

const connectionString = ['postgres://user', 'not-a-secret@localhost/db'].join(':');

// Runs `action` with a stand-in parent environment and platform, restoring both afterwards.
function withParent<Result>(environment: NodeJS.ProcessEnv, platform: NodeJS.Platform, action: () => Result): Result {
  const originalEnvironment = Object.getOwnPropertyDescriptor(process, 'env');
  const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(originalEnvironment && originalPlatform);
  Object.defineProperty(process, 'env', { ...originalEnvironment, value: environment });
  Object.defineProperty(process, 'platform', { ...originalPlatform, value: platform });
  try {
    return action();
  } finally {
    Object.defineProperty(process, 'env', originalEnvironment);
    Object.defineProperty(process, 'platform', originalPlatform);
  }
}

test('childEnvironment copies the parent environment without its connection string', () => {
  const parent = {
    PATH: '/usr/bin',
    DATABASE_URL: connectionString,
    PROD_DATABASE_URL: connectionString,
    DB_PASSWORD: 'placeholder',
    MYSQL_PWD: 'placeholder',
    PWD: '/work',
    KEEP: 'yes',
  };
  const environment = withParent(parent, 'linux', () => childEnvironment());
  assert.deepEqual(environment, { PATH: '/usr/bin', PWD: '/work' });
});

test('vendor-only build environments disable replay across direct and nested checks', () => {
  for (const name of ['TF_BUILD', 'JENKINS_URL', 'TEAMCITY_VERSION', 'CODEBUILD_BUILD_ID']) {
    const parent = { LOADWISE_REPLAY: '1', [name]: 'build-server' };
    withParent(parent, 'linux', () => {
      for (const command of ['check', 'cli', 'lsp', 'watch', 'tui']) {
        assert.deepEqual(engineEnvironment([command], {}), {}, command);
      }
      assert.deepEqual(cliEnvironment(['check'], {}), {});
      assert.deepEqual(engineEnvironment(['check', '--online'], { CI: 'custom' }), { CI: 'custom' });
      assert.deepEqual(engineEnvironment(['check'], { LOADWISE_REPLAY: '0' }), { LOADWISE_REPLAY: '0' });
    });
  }
});

test('build replay detection respects empty values, explicit opt-in and Windows casing', () => {
  const check = () => engineEnvironment(['check'], {});
  const parent = { LOADWISE_REPLAY: '1', TF_BUILD: '', teamcity_version: 'builder' };
  assert.deepEqual(withParent(parent, 'linux', check), { LOADWISE_REPLAY: '1' });
  const windows = { loadwise_replay: '1', teamcity_version: 'builder', ci: '' };
  assert.deepEqual(withParent(windows, 'win32', check), { ci: '' });
  const override = () => engineEnvironment(['cli'], { LOADWISE_REPLAY: '1' });
  assert.deepEqual(withParent({ TF_BUILD: 'true' }, 'linux', override), {});
  assert.deepEqual(withParent({}, 'linux', override), { LOADWISE_REPLAY: '1' });
});

test('childEnvironment applies overrides on top of the copy, including removals', () => {
  const parent = { NO_COLOR: '0', FORCE_COLOR: '1' };
  const environment = withParent(parent, 'linux', () =>
    childEnvironment({ NO_COLOR: '1', FORCE_COLOR: undefined, LOADWISE_EDITOR_SCAN: '1', UNLISTED: 'child' }),
  );
  assert.deepEqual(environment, { NO_COLOR: '1', FORCE_COLOR: undefined, LOADWISE_EDITOR_SCAN: '1' });
});

test('childEnvironment matches allowed names case-insensitively only on Windows', () => {
  const parent = { Path: '/bin', Database_Url: connectionString, MySql_Pwd: 'placeholder' };
  assert.deepEqual(
    withParent(parent, 'win32', () => childEnvironment()),
    { Path: '/bin' },
  );
  assert.deepEqual(
    withParent(parent, 'linux', () => childEnvironment()),
    {},
  );
});

test('childEnvironment never reads unlisted parent values or unrelated Git settings', () => {
  const allowed = {
    GIT_WORK_TREE: '/tree',
    GIT_INDEX_FILE: '/index',
    LOADWISE_CONFIG: 'project.json',
    LOADWISE_CPU_PROBE_ENGINE: '/bin/engine',
    LOADWISE_CPU_PROBE_RECORD: '/profiles/cpu.json',
    LOADWISE_PGO_PROFILE_DIR: '/profiles',
  };
  const parent = {
    ...allowed,
    GIT_CONFIG_COUNT: '2',
    GIT_CONFIG_KEY_0: 'http.extraHeader',
    GIT_CONFIG_KEY_1: 'core.hooksPath',
    GIT_CONFIG_VALUE_1: '.hooks',
  };
  for (const name of ['GIT_CONFIG_VALUE_0', 'LOADWISE_UNKNOWN', 'DATABASE_URL', 'GITHUB_TOKEN', 'OTHER']) {
    Object.defineProperty(parent, name, { enumerable: true, get: () => assert.fail('unexpected read of ' + name) });
  }
  assert.deepEqual(
    withParent(parent, 'linux', () => childEnvironment()),
    {
      ...allowed,
      GIT_CONFIG_COUNT: '1',
      GIT_CONFIG_KEY_0: 'core.hooksPath',
      GIT_CONFIG_VALUE_0: '.hooks',
    },
  );
});

const proxySettings = {
  HTTPS_PROXY: 'http://user:placeholder@proxy.example:8080',
  http_proxy: 'http://proxy.example:8080',
  ALL_PROXY: 'socks5://proxy.example',
  no_proxy: 'localhost',
  NODE_USE_ENV_PROXY: '1',
  npm_config_proxy: 'http://proxy.example:8080',
  npm_config_https_proxy: 'http://proxy.example:8080',
  npm_config_noproxy: 'localhost',
};

test('only launches that use the network receive the proxy settings, and never a token', () => {
  const parent = {
    PATH: '/bin',
    ...proxySettings,
    NPM_TOKEN: 'placeholder',
    npm_config__authToken: 'placeholder',
    DATABASE_URL: connectionString,
  };
  for (const platform of ['linux', 'win32'] as const) {
    withParent(parent, platform, () => {
      const online = { PATH: '/bin', ...proxySettings };
      assert.deepEqual(childEnvironment(), { PATH: '/bin' });
      assert.deepEqual(networkEnvironment(), online);
      assert.deepEqual(engineEnvironment(['check'], {}), { PATH: '/bin' });
      assert.deepEqual(engineEnvironment(['sec-deps', '--online'], {}), online);
      assert.deepEqual(engineEnvironment(['check', '--', '--online'], {}), { PATH: '/bin' });
      assert.deepEqual(cliEnvironment(['check', '--online'], {}), online);
      assert.deepEqual(cliEnvironment(['check', '--', '--online'], {}), { PATH: '/bin' });
    });
  }
});

test('the crash report destination reaches another CLI process but no other child', () => {
  const parent = { LOADWISE_SENTRY_DSN: 'https://key@sentry.example/1' };
  withParent(parent, 'linux', () => {
    assert.deepEqual(cliEnvironment(['check'], {}), parent);
    assert.deepEqual(engineEnvironment(['check'], {}), {});
    assert.deepEqual(networkEnvironment(), {});
  });
});
