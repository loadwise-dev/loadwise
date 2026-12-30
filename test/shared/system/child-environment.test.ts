import assert from 'node:assert/strict';
import test from 'node:test';
import { childEnvironment } from '../../../lib/shared/system/child-environment.js';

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
