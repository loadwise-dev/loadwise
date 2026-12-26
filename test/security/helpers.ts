// Shared by the security tests that run the real command.
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';
import { tempProject, type CleanupContext } from '../shared/temp-project.js';
import type { SecReport } from '../types/security.js';

const cliPath = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function parseSecReport(stdout: string): SecReport {
  return JSON.parse(stdout);
}

// The `loadwise sec --json` report of a fresh project holding `files`. Rules hidden by default are opted in, so a
// fixture asserts what is detected.
function secReport(context: CleanupContext, files: Record<string, string>): SecReport {
  const root = tempProject(context, { 'loadwise.config.json': reviewFirstOptInConfig, ...files });
  const run = spawnSync(process.execPath, [cliPath, 'sec', '--json'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return parseSecReport(run.stdout);
}

// Minimal declaration packages. Each entry is a path under a test project and its contents.
const stubs = {
  express: {
    'node_modules/express/index.d.ts': [
      'export interface Request { body: any; query: Record<string, string>; params: Record<string, string>;',
      '  headers: Record<string, string>; user?: { id: string }; get(name: string): string | undefined }',
      'export interface Response { send(body: unknown): Response; redirect(url: string): void }',
      'export interface Router { get(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router;',
      '  post(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router }',
      'export function Router(): Router;',
      'declare function express(): Router; export default express;',
    ].join('\n'),
  },
};

export { cliPath, parseSecReport, secReport, stubs };
