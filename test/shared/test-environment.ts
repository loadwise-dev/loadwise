// The test environment: Git settings test/manual-session.ts applies to every test process (children inherit them
// through the environment), and the machine check in test-environment.test.ts.
import fs from 'node:fs';
import path from 'node:path';

const testAuthorName = 'Loadwise Test';
const testAuthorEmail = 'test@example.test';
const emptyGitConfigName = 'loadwise-test-empty.gitconfig';
export const strictTestEnvironmentVariable = 'LOADWISE_STRICT_TEST_ENV';

/**
 * Git variables that keep test repositories away from the developer's own Git setup. A global `commit.gpgsign`,
 * `core.hooksPath` or `init.templateDir`, or the `core.autocrlf=true` that Git for Windows ships in its system config,
 * would otherwise change what a test commits, hang on a signing prompt or run the developer's hooks. A test that needs
 * a setting still sets it in its own repository.
 */
export function isolatedGitEnvironment(temporaryRoot: string): Record<string, string> {
  const emptyConfig = path.join(temporaryRoot, emptyGitConfigName);
  // Appending nothing creates the file without truncating it under a concurrent test process.
  fs.writeFileSync(emptyConfig, '', { flag: 'a' });
  return {
    GIT_CONFIG_NOSYSTEM: '1',
    GIT_CONFIG_GLOBAL: emptyConfig,
    GIT_AUTHOR_NAME: testAuthorName,
    GIT_AUTHOR_EMAIL: testAuthorEmail,
    GIT_COMMITTER_NAME: testAuthorName,
    GIT_COMMITTER_EMAIL: testAuthorEmail,
    GIT_TERMINAL_PROMPT: '0',
  };
}

/**
 * The nearest folder above `directory` that holds `node_modules`. Node and TypeScript resolution walk up past a test
 * project's own package.json, so packages installed there resolve in tests on this machine and not on CI.
 */
export function nodeModulesAncestor(directory: string): string | undefined {
  for (let current = path.dirname(directory); ; current = path.dirname(current)) {
    if (fs.existsSync(path.join(current, 'node_modules'))) return current;
    if (path.dirname(current) === current) return undefined;
  }
}

export function nodeModulesAncestorMessage(temporaryRoot: string, ancestor: string): string {
  return (
    `Test projects under ${temporaryRoot} can resolve packages from ${path.join(ancestor, 'node_modules')}, ` +
    'so their findings can differ from CI. Move or remove that folder to match CI.'
  );
}

/** Keep CLI child processes out of the developer's home, review inbox and scan cache. */
export function isolatedCliEnvironment(directory: string, parent: NodeJS.ProcessEnv = process.env): NodeJS.ProcessEnv {
  return {
    ...parent,
    HOME: directory,
    USERPROFILE: directory,
    LOCALAPPDATA: directory,
    XDG_STATE_HOME: directory,
    LOADWISE_NO_CACHE: '1',
    LOADWISE_AGENT: '0',
    LOADWISE_CRASH_REPORTS: '0',
    LOADWISE_SENTRY_DSN: '',
  };
}
