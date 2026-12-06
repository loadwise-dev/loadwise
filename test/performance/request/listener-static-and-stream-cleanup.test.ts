import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

test('listener leak ignores static readonly literal lists and flags mutable or escaping static lists', () => {
  const clean = `
    export class ClusterManager {
      public static readonly signals: NodeJS.Signals[] = ['SIGTERM', 'SIGINT'];
      public static start() {
        for (const signal of this.signals) {
          process.on(signal, () => this.shutdown(signal));
        }
      }
      private static shutdown(_signal: NodeJS.Signals) {}
    }
  `;
  assert.deepEqual(
    lint(clean).filter((finding) => finding.ruleId === 'node-event-listener-leak'),
    [],
  );

  const controls = `
    declare function getSignals(): NodeJS.Signals[];
    export class BadCluster {
      public static mutableSignals: NodeJS.Signals[] = ['SIGTERM', 'SIGINT'];
      public static readonly dynamicSignals: NodeJS.Signals[] = getSignals();
      public static readonly escapingSignals: NodeJS.Signals[] = ['SIGTERM', 'SIGINT'];
      public static start() {
        for (const signal of this.mutableSignals) {
          process.on(signal, () => {});
        }
        for (const signal of this.dynamicSignals) {
          process.on(signal, () => {});
        }
        this.escapingSignals.push('SIGHUP');
        for (const signal of this.escapingSignals) {
          process.on(signal, () => {});
        }
      }
    }
  `;
  assert.deepEqual(
    lint(controls)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map((finding) => finding.line),
    [9, 12, 16],
  );
});

test('listener leak recognizes request-owned streams cleaned up by destroyOnDisconnect and piped to res', () => {
  const clean = `
    interface ResponseLike {
      closed?: boolean;
      destroyed?: boolean;
      writableEnded?: boolean;
      on(event: string, cb: () => void): void;
      end(): void;
    }
    interface StreamLike {
      on(event: string, cb: (err: Error) => void): StreamLike;
      pipe(dest: ResponseLike): void;
      destroy(): void;
    }
    function destroyOnDisconnect(res: ResponseLike, destroy: () => void): boolean {
      if (res.closed || res.destroyed) {
        destroy();
        return true;
      }
      res.on('close', () => {
        if (!res.writableEnded) destroy();
      });
      return false;
    }
    declare function stream(): Promise<StreamLike>;
    export async function assetHandler(_req: unknown, res: ResponseLike) {
      const sourceStream = await stream();
      if (destroyOnDisconnect(res, () => sourceStream.destroy())) {
        return undefined;
      }
      sourceStream
        .on('error', () => {
          sourceStream.destroy();
          res.end();
        })
        .pipe(res);
    }
  `;
  assert.deepEqual(
    lint(clean).filter((finding) => finding.ruleId === 'node-event-listener-leak'),
    [],
  );

  const controls = `
    interface ResponseLike {
      closed?: boolean;
      writableEnded?: boolean;
      on(event: string, cb: () => void): void;
      end(): void;
    }
    interface StreamLike {
      on(event: string, cb: (err: Error) => void): StreamLike;
      pipe(dest: ResponseLike): void;
      destroy(): void;
    }
    function destroyOnDisconnect(res: ResponseLike, destroy: () => void): boolean {
      res.on('close', () => {
        if (!res.writableEnded) destroy();
      });
      return false;
    }
    function noopWrapper(_res: ResponseLike, _destroy: () => void): boolean {
      return false;
    }
    declare function stream(): Promise<StreamLike>;
    declare const otherStream: StreamLike;
    const retained: StreamLike[] = [];
    export async function noCleanup(_req: unknown, res: ResponseLike) {
      const sourceStream = await stream();
      sourceStream.on('error', () => sourceStream.destroy()).pipe(res);
    }
    export async function wrongTarget(_req: unknown, res: ResponseLike) {
      const sourceStream = await stream();
      if (destroyOnDisconnect(res, () => otherStream.destroy())) return;
      sourceStream.on('error', () => sourceStream.destroy()).pipe(res);
    }
    export async function fakeHelper(_req: unknown, res: ResponseLike) {
      const sourceStream = await stream();
      if (noopWrapper(res, () => sourceStream.destroy())) return;
      sourceStream.on('error', () => sourceStream.destroy()).pipe(res);
    }
    export async function escapes(_req: unknown, res: ResponseLike) {
      const sourceStream = await stream();
      if (destroyOnDisconnect(res, () => sourceStream.destroy())) return;
      retained.push(sourceStream);
      sourceStream.on('error', () => sourceStream.destroy()).pipe(res);
    }
  `;
  assert.deepEqual(
    lint(controls)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map((finding) => finding.line),
    [27, 32, 37, 43],
  );
});
