// Drives the built `loadwise lsp` over stdio on a small real project, the way an editor does, and
// records how long a save takes to reach the user as diagnostics.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import type { TestContext } from 'node:test';
import type { ChildProcess } from 'node:child_process';
import { isRecord } from '../../lib/shared/system/is-record.js';
import { removeEditorSignalFolder } from '../shared/editor-signal-cleanup.js';
import { createTempDirectory, removeTempDirectory } from '../shared/temp-project.js';
import { startLspClient, until } from './lsp-client.js';
import type { LspClient } from './lsp-client.js';

const sequentialRule = 'sequential-http-in-loop';
const slowSource = `export async function load(ids: string[]) {
  const out: string[] = [];
  for (const id of ids) {
    out.push(await fetch('/x/' + id).then((response) => response.text()));
  }
  return out;
}
`;
const cleanSource = `export async function load(ids: string[]) {
  return Promise.all(ids.map((id) => fetch('/x/' + id).then((response) => response.text())));
}
`;
const otherSource = 'export function double(items: number[]) { return items.map((item) => item * 2); }\n';
const scanTimeoutMs = 180_000;
const shutdownTimeoutMs = 5_000;

interface Project {
  root: string;
  uri(file: string): string;
  write(file: string, text: string): void;
  /** Removes the project and its editor signal folder; the editor hook runs it once the server has exited. */
  remove(): void;
}

function createProject(): Project {
  const base = createTempDirectory('loadwise-save-');
  const root = path.join(base, 'shop');
  fs.mkdirSync(root);
  const project: Project = {
    root,
    uri: (file) => pathToFileURL(path.join(root, file)).href,
    write: (file, text) => fs.writeFileSync(path.join(root, file), text),
    remove: () => {
      removeEditorSignalFolder({ after: (cleanup: () => void) => cleanup() }, root);
      try {
        removeTempDirectory(base);
      } catch {
        // Windows keeps a folder locked until the killed checker exits; a leftover temporary folder is harmless.
      }
    },
  };
  project.write('package.json', '{"name":"shop","type":"module"}\n');
  project.write(
    'tsconfig.json',
    '{"compilerOptions":{"strict":true,"target":"es2022","module":"nodenext"},"include":["*.ts"]}\n',
  );
  // sequential-http-in-loop is hidden by default; an explicit level shows it.
  project.write('loadwise.config.json', JSON.stringify({ rules: { [sequentialRule]: 'warn' } }));
  project.write('orders.ts', slowSource);
  project.write('other.ts', otherSource);
  return project;
}

async function startEditor(context: TestContext, project: Project): Promise<LspClient> {
  const client = startLspClient(project.root);
  client.onRequest('workspace/configuration', () => [null]);
  client.onRequest('window/showMessageRequest', () => null);
  context.after(async () => {
    if (hasExited(client.child)) {
      project.remove();
      return;
    }
    await Promise.race([
      client.request('shutdown').catch(() => {}),
      new Promise((done) => setTimeout(done, shutdownTimeoutMs)),
    ]);
    client.notify('exit');
    await Promise.race([client.exited, new Promise((done) => setTimeout(done, shutdownTimeoutMs))]);
    if (!hasExited(client.child)) {
      client.child.kill();
      await client.exited;
    }
    // Only now: a running server can still write into its signal folder while it is being removed.
    project.remove();
  });
  const rootUri = pathToFileURL(project.root).href;
  await client.request('initialize', {
    processId: process.pid,
    rootUri,
    workspaceFolders: [{ uri: rootUri, name: 'shop' }],
    capabilities: {
      workspace: { workspaceFolders: true, configuration: true, didChangeWatchedFiles: { dynamicRegistration: true } },
      window: { workDoneProgress: true },
    },
  });
  client.notify('initialized', {});
  return client;
}

// A server killed by a signal reports exitCode null and signalCode set.
function hasExited(child: ChildProcess): boolean {
  return child.exitCode !== null || child.signalCode !== null;
}

function ruleIds(client: LspClient, uri: string): string[] {
  return (client.diagnostics.get(uri) ?? []).map((diagnostic) =>
    String(isRecord(diagnostic) ? diagnostic.code : undefined),
  );
}

function publishes(client: LspClient, uri: string) {
  return client.notifications.filter(
    ({ method, params }) => method === 'textDocument/publishDiagnostics' && isRecord(params) && params.uri === uri,
  );
}

// A scan reports through one progress begin and end; the server has settled once they pair up.
function scanIdle(client: LspClient): boolean {
  const count = (kind: string) =>
    client.notifications.filter(
      ({ method, params }) => method === '$/progress' && JSON.stringify(params).includes(`"kind":"${kind}"`),
    ).length;
  const begun = count('begin');
  return begun > 0 && begun === count('end');
}

function save(client: LspClient, project: Project, file: string, text: string, version: number): void {
  project.write(file, text);
  client.notify('textDocument/didChange', {
    textDocument: { uri: project.uri(file), version },
    contentChanges: [{ text }],
  });
  client.notify('textDocument/didSave', { textDocument: { uri: project.uri(file) } });
}

function open(client: LspClient, project: Project, file: string, text: string): void {
  client.notify('textDocument/didOpen', {
    textDocument: { uri: project.uri(file), languageId: 'typescript', version: 1, text },
  });
}

test(
  'opening a file shows its findings, a save updates them and the latency is recorded',
  { timeout: 600_000 },
  async (context) => {
    const project = createProject();
    const client = await startEditor(context, project);
    const ordersUri = project.uri('orders.ts');
    const started = performance.now();
    open(client, project, 'orders.ts', slowSource);
    await until(() => ruleIds(client, ordersUri).includes(sequentialRule), 'diagnostics after open', scanTimeoutMs);
    context.diagnostic(`open to first diagnostics: ${Math.round(performance.now() - started)} ms`);
    await until(() => scanIdle(client), 'the running scan to finish', scanTimeoutMs);

    const savedAt = performance.now();
    const before = publishes(client, ordersUri).length;
    const logsAtFirstSave = client.logs().length;
    save(client, project, 'orders.ts', cleanSource, 2);
    await until(() => !ruleIds(client, ordersUri).includes(sequentialRule), 'diagnostics after save', scanTimeoutMs);
    const latency = Math.round(performance.now() - savedAt);
    context.diagnostic(
      `save to updated diagnostics: ${latency} ms (${publishes(client, ordersUri).length - before} publishes)`,
    );
    assert.deepEqual(
      ruleIds(client, ordersUri).filter((rule) => rule === sequentialRule),
      [],
    );

    // Once the first save of a kind has been seen, a script edit leaves security's project files alone.
    // The first save of a script reruns security; waiting for that run keeps the second save out of its
    // debounce window, where the two would merge into one scan. It also proves security runs at all, so an
    // empty check below means it was skipped.
    await until(
      () =>
        client
          .logs()
          .slice(logsAtFirstSave)
          .some((line) => /loadwise sec — \d+ finding/.test(line)),
      'security after the first save of a script',
      scanTimeoutMs,
    );
    await until(() => scanIdle(client), 'the running scan to finish', scanTimeoutMs);
    const logsBefore = client.logs().length;
    const secondSaveAt = performance.now();
    save(client, project, 'orders.ts', slowSource, 3);
    await until(
      () => ruleIds(client, ordersUri).includes(sequentialRule),
      'diagnostics after a second save',
      scanTimeoutMs,
    );
    context.diagnostic(`second save to updated diagnostics: ${Math.round(performance.now() - secondSaveAt)} ms`);
    await until(
      () =>
        client
          .logs()
          .slice(logsBefore)
          .some((line) => /loadwise maint — \d+ finding/.test(line)),
      'maintainability after the second save',
      scanTimeoutMs,
    );
    await until(() => scanIdle(client), 'the scan after the second save to finish', scanTimeoutMs);
    assert.deepEqual(
      client
        .logs()
        .slice(logsBefore)
        .filter((line) => /loadwise sec — \d+ finding/.test(line)),
      [],
      'security project files were not rescanned',
    );
  },
);

test(
  'rapid successive saves publish the latest state and never revert to an older one',
  { timeout: 600_000 },
  async (context) => {
    const project = createProject();
    const client = await startEditor(context, project);
    const ordersUri = project.uri('orders.ts');
    open(client, project, 'orders.ts', slowSource);
    await until(() => ruleIds(client, ordersUri).includes(sequentialRule), 'diagnostics after open', scanTimeoutMs);
    await until(() => scanIdle(client), 'the running scan to finish', scanTimeoutMs);

    const before = publishes(client, ordersUri).length;
    save(client, project, 'orders.ts', cleanSource, 2);
    save(client, project, 'orders.ts', slowSource, 3);
    save(client, project, 'orders.ts', cleanSource, 4);
    const lastSaveAt = performance.now();
    await until(() => !ruleIds(client, ordersUri).includes(sequentialRule), 'the latest save', scanTimeoutMs);
    context.diagnostic(`last of three rapid saves to diagnostics: ${Math.round(performance.now() - lastSaveAt)} ms`);
    // Anything arriving later must not bring the older finding back.
    await until(() => scanIdle(client), 'the running scan to finish', scanTimeoutMs);
    const later = publishes(client, ordersUri).slice(before);
    const lastWithFinding = later.findLastIndex(({ params }) => JSON.stringify(params).includes(sequentialRule));
    const lastClean = later.findLastIndex(({ params }) => !JSON.stringify(params).includes(sequentialRule));
    assert.ok(lastClean > lastWithFinding, 'the final publication for the file reflects the last save');
  },
);

test(
  'closing a file keeps the folder diagnostics and sends no failure notice',
  { timeout: 600_000 },
  async (context) => {
    const project = createProject();
    const client = await startEditor(context, project);
    const ordersUri = project.uri('orders.ts');
    open(client, project, 'orders.ts', slowSource);
    await until(() => ruleIds(client, ordersUri).includes(sequentialRule), 'diagnostics after open', scanTimeoutMs);
    client.notify('textDocument/didClose', { textDocument: { uri: ordersUri } });
    // The reply proves the server handled the close, since it answers requests in order.
    await client.request('textDocument/codeAction', {
      textDocument: { uri: ordersUri },
      range: { start: { line: 0, character: 0 }, end: { line: 0, character: 0 } },
      context: { diagnostics: [] },
    });
    await until(() => scanIdle(client), 'the running scan to finish', scanTimeoutMs);
    assert.ok(ruleIds(client, ordersUri).includes(sequentialRule), 'the folder finding survives the close');
    const notices = client.serverRequests.filter(({ method }) => method === 'window/showMessageRequest');
    assert.deepEqual(notices, []);
  },
);
