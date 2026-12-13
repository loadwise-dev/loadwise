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
    KEEP: 'yes',
  };
  const environment = withParent(parent, 'linux', () => childEnvironment());
  assert.deepEqual(environment, { PATH: '/usr/bin', KEEP: 'yes' });
});

test('childEnvironment applies overrides on top of the copy, including removals', () => {
  const parent = { NO_COLOR: '0', DROPPED: 'parent' };
  const environment = withParent(parent, 'linux', () =>
    childEnvironment({ NO_COLOR: '1', DROPPED: undefined, ADDED: 'child' }),
  );
  assert.deepEqual(environment, { NO_COLOR: '1', DROPPED: undefined, ADDED: 'child' });
});

test('childEnvironment leaves out the connection string in any case on Windows, where names ignore case', () => {
  const parent = { Database_Url: connectionString };
  assert.deepEqual(
    withParent(parent, 'win32', () => childEnvironment()),
    {},
  );
  assert.deepEqual(
    withParent(parent, 'linux', () => childEnvironment()),
    parent,
  );
});
