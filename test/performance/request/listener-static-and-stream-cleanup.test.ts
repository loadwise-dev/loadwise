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

const listenerLeaks = (source: string) =>
  lint(source).filter((finding) => finding.ruleId === 'node-event-listener-leak');

test('listener leak ignores loops over a list derived from literals but flags a derived list that is used elsewhere', () => {
  const derived = `
    declare const map: { on(event: string, layer: string, handler: () => void): void };
    const activeLayers = ['point', 'line'].flatMap((name) => [name + '.hot', name + '.cold']);
    export function setup(handler: () => void) {
      for (const layer of activeLayers) map.on('mousedown', layer, handler);
    }
  `;
  assert.deepEqual(listenerLeaks(derived), []);
  assert.equal(listenerLeaks(`${derived}\nexport function add(name: string) { activeLayers.push(name); }`).length, 1);
  assert.equal(
    listenerLeaks(
      derived
        .replace("['point', 'line']", 'getLayers()')
        .replace('declare const', 'declare function getLayers(): string[];\n declare const'),
    ).length,
    1,
  );
});

test('listener leak ignores a one-shot terminal listener on an emitter obtained in the same iteration', () => {
  const source = `
    import { EventEmitter } from 'node:events';
    declare function open(id: string): Promise<EventEmitter>;
    export async function openAll(ids: string[], pending: Set<EventEmitter>) {
      for (const id of ids) {
        const stream = await open(id);
        pending.add(stream);
        stream.on('close', () => pending.delete(stream));
      }
    }
  `;
  assert.deepEqual(listenerLeaks(source), []);
  assert.equal(listenerLeaks(source.replace("'close'", "'data'")).length, 1);
  assert.equal(
    listenerLeaks(
      source
        .replace('const stream = await open(id);', '')
        .replace('async function openAll(', 'async function openAll(stream: EventEmitter, '),
    ).length,
    1,
  );
});

test('listener leak ignores a listener that another method of the class removes with the same handler', () => {
  const source = `
    import { EventEmitter } from 'node:events';
    export class Manager {
      private handlers = new Map<string, () => void>();
      private handlerFor(field: string) { return this.handlers.get(field)!; }
      init(events: EventEmitter, fields: string[]) {
        fields.forEach((field) => {
          events.on(\`edited.\${field}\`, this.handlerFor(field));
        });
      }
      reset(events: EventEmitter, fields: string[]) {
        fields.forEach((field) => {
          events.removeListener(\`edited.\${field}\`, this.handlerFor(field));
        });
      }
    }
  `;
  assert.deepEqual(listenerLeaks(source), []);
  assert.equal(
    listenerLeaks(
      source.replace(
        'events.removeListener(`edited.${field}`, this.handlerFor(field))',
        'events.removeListener(`edited.${field}`, () => {})',
      ),
    ).length,
    1,
  );
  assert.equal(
    listenerLeaks(
      source
        .replace(
          'this.handlerFor(field));\n        });\n      }\n    }',
          'this.handlerFor(field));\n        });\n      }\n    }',
        )
        .replace('reset(', 'unrelated(')
        .replace('removeListener', 'emit'),
    ).length,
    1,
  );
});

test('listener leak keeps a terminal listener on an emitter a loop obtains without iteration input', () => {
  const source = `
    import { EventEmitter } from 'node:events';
    declare function getSharedBus(): EventEmitter;
    export function watchAll(ids: string[], onClose: () => void) {
      for (const id of ids) {
        const bus = getSharedBus();
        bus.on('close', onClose);
      }
    }
  `;
  assert.equal(listenerLeaks(source).length, 1);
  assert.deepEqual(listenerLeaks(source.replace('const bus = getSharedBus();', 'const bus = new EventEmitter();')), []);
});

test('listener leak does not accept removing a separately bound handler as cleanup', () => {
  const source = `
    import { EventEmitter } from 'node:events';
    export class Reader {
      onData() {}
      init(events: EventEmitter, fields: string[]) {
        fields.forEach((field) => {
          events.on(field, this.onData.bind(this));
        });
      }
      reset(events: EventEmitter, fields: string[]) {
        fields.forEach((field) => {
          events.removeListener(field, this.onData.bind(this));
        });
      }
    }
  `;
  assert.equal(listenerLeaks(source).length, 1);
  assert.deepEqual(listenerLeaks(source.replaceAll('this.onData.bind(this)', 'this.onData')), []);
});
