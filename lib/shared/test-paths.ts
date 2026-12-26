// Whether a file's path names test code.
import path from 'node:path';
import { normalizeSlashes } from './system/posix-path.js';

export type TestPathKind = 'test-file' | 'test-directory' | 'fixture' | 'helper' | 'e2e';

const TEST_FILE_PATTERN = /[.-](?:i?(?:spec|test)|int-spec|test-d)\.[cm]?[jt]sx?$/i;
const TEST_DIRECTORY_PATTERN = /(?:^|\/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint)\//i;
const TEST_FIXTURE_PATTERN = /(?:^|\/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)\//i;
const TEST_HELPER_DIRECTORY_PATTERN = /(?:^|\/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)\//i;
const TEST_HELPER_FILE_PATTERN =
  /(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$/i;
const E2E_FILE_PATTERN = /[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)\.[cm]?[jt]sx?$/i;
const E2E_DIRECTORY_PATTERN = /(?:^|\/)(?:e2e|cypress|playwright)\//i;

/** Classifies a path relative to its project, so ancestor directories do not influence the result. */
export function testPathKind(file: string): TestPathKind | undefined {
  const normalized = normalizeSlashes(file);
  const baseName = path.posix.basename(normalized);
  if (TEST_FIXTURE_PATTERN.test(normalized)) return 'fixture';
  if (TEST_HELPER_DIRECTORY_PATTERN.test(normalized) || TEST_HELPER_FILE_PATTERN.test(baseName)) return 'helper';
  if (E2E_FILE_PATTERN.test(baseName) || E2E_DIRECTORY_PATTERN.test(normalized)) return 'e2e';
  if (TEST_FILE_PATTERN.test(baseName)) return 'test-file';
  if (TEST_DIRECTORY_PATTERN.test(normalized)) return 'test-directory';
}
