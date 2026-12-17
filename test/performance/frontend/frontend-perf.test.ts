import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import ts from 'typescript';
import { createRuleContext, lint, withProgram, requireContextualReason } from '../helpers.js';
import { checkFrontendFile } from '../../../lib/performance/frontend/frontend-perf.js';
import siteFixes from '../../../lib/performance/site-fixes/frontend-fixes.js';
import type { Node } from 'typescript';
import type { Finding, FixResult, ProgramAdapter, SiteFixInput, TextEdit } from '../../../lib/shared/types.js';
import type { NodeFinding } from '../../types/node-finding.js';
import { packagePath } from '../../../lib/shared/package-root.js';

const packages = {
  'node_modules/react/index.d.ts': `
    export declare function useEffect(effect: () => void | (() => void), deps?: unknown[]): void;
    export declare function useLayoutEffect(effect: () => void | (() => void), deps?: unknown[]): void;
    export declare function memo<T>(component: T): T;
  `,
  'node_modules/rxjs/index.d.ts': `
    export declare class Observable<T> {
      subscribe(next: (value: T) => void): { unsubscribe(): void };
      pipe(...operators: unknown[]): Observable<T>;
    }
    export declare class Subject<T> extends Observable<T> { next(value: T): void }
    export declare function interval(period: number): Observable<number>;
    export declare function of<T>(value: T): Observable<T>;
    export declare function first(): unknown;
    export declare function takeUntil(notifier: unknown): unknown;
    export declare function last(): unknown;
    export declare function takeLast(count: number): unknown;
    export declare function switchMap<T>(project: () => Observable<T>): unknown;
    export declare const EMPTY: Observable<never>;
  `,
  'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
  'node_modules/@angular/core/rxjs-interop/index.d.ts': 'export declare function takeUntilDestroyed(): unknown;',
  'node_modules/@angular/common/index.d.ts': `
    import { Observable } from 'rxjs';
    export declare class HttpClient { get<T>(url: string): Observable<T> }
  `,
  'node_modules/vue/index.d.ts': `
    export declare function defineComponent<T>(options: T): T;
    export declare function onMounted(callback: () => void): void;
    export declare function onUnmounted(callback: () => void): void;
    export declare function h(tag: string, props?: unknown, children?: unknown): unknown;
  `,
  'node_modules/lodash/index.d.ts':
    'declare const _: { debounce: Function }; export default _; export declare function debounce(): void;',
  'node_modules/lodash/debounce.d.ts': 'declare const debounce: unknown; export default debounce;',
  'node_modules/moment/index.d.ts': 'declare function moment(): unknown; export default moment;',
  'node_modules/date-fns/index.d.ts': 'export declare const format: unknown;',
};

// The program reads lib.dom so DOM declarations resolve; the file under test keeps its own
// extension.
function findings(
  source: string,
  fileName = 'view.tsx',
  extraFiles: Readonly<Record<string, string>> = {},
  verbatimModuleSyntax = false,
): NodeFinding[] {
  const options = {
    lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'],
    jsx: ts.JsxEmit.Preserve,
    experimentalDecorators: true,
    verbatimModuleSyntax,
  };
  return withProgram(
    'export {};',
    { ...packages, [fileName]: source, ...extraFiles },
    (program: ProgramAdapter) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith(fileName));
      assert.ok(sourceFile);
      const found: NodeFinding[] = [];
      const context = createRuleContext(program, {
        report(node: Node, ruleId: string, message: string, contextualReason?: string) {
          found.push({ ruleId, message, contextualReason, node });
        },
      });
      checkFrontendFile(sourceFile, context);
      return found;
    },
    options,
  );
}

function only(
  source: string,
  ruleId: string,
  fileName?: string,
  extraFiles?: Readonly<Record<string, string>>,
): NodeFinding[] {
  return findings(source, fileName, extraFiles).filter((finding: Finding) => finding.ruleId === ruleId);
}

function siteFixInput(finding: NodeFinding): SiteFixInput {
  return { finding, node: leftmostNode(finding.node), load: () => null };
}

function editsOf(fix: FixResult | undefined): TextEdit[] {
  assert.ok(fix?.edits);
  return fix.edits;
}

function leftmostNode(node: Node): Node {
  let current = node;
  while (current.getChildren().length > 0) current = current.getChildren()[0];
  return current;
}

const REACT_IMPORT = "import { useEffect, memo } from 'react';\n";

test('react-missing-cleanup reports a window listener in an effect without cleanup', () => {
  const found = only(
    `${REACT_IMPORT}export function A() { useEffect(() => { window.addEventListener('keydown', () => {}); }, []); return null; }`,
    'react-missing-cleanup',
  );
  assert.equal(found.length, 1);
  assert.equal(found[0].contextualReason, undefined);
});

test('react-missing-cleanup reports setInterval and stays quiet for a one-shot setTimeout', () => {
  const interval = `${REACT_IMPORT}export function A() { useEffect(() => { setInterval(() => {}, 1000); }, []); return null; }`;
  const timeout = `${REACT_IMPORT}export function A() { useEffect(() => { setTimeout(() => {}, 1000); }, []); return null; }`;
  assert.equal(only(interval, 'react-missing-cleanup').length, 1);
  assert.deepEqual(only(timeout, 'react-missing-cleanup'), []);
});

test('react-missing-cleanup accepts a returned cleanup and element-owned listeners', () => {
  const cleaned = `${REACT_IMPORT}export function A() { useEffect(() => { const id = setInterval(() => {}, 1); return () => clearInterval(id); }, []); return null; }`;
  const element = `${REACT_IMPORT}export function A(p: { el: HTMLElement }) { useEffect(() => { p.el.addEventListener('click', () => {}); }, []); return null; }`;
  assert.deepEqual(only(cleaned, 'react-missing-cleanup'), []);
  assert.deepEqual(only(element, 'react-missing-cleanup'), []);
});

test('react-missing-cleanup requires useEffect to come from react', () => {
  const local =
    'function useEffect(callback: () => void) { callback(); }\nuseEffect(() => { setInterval(() => {}, 1); });';
  assert.deepEqual(only(local, 'react-missing-cleanup'), []);
});

test('react-missing-cleanup reports observers as contextual and rxjs subscriptions by source', () => {
  const observer = `${REACT_IMPORT}export function A() { useEffect(() => { new ResizeObserver(() => {}); }, []); return null; }`;
  const [observerFinding] = only(observer, 'react-missing-cleanup');
  assert.ok(observerFinding.contextualReason);
  assert.match(requireContextualReason(observerFinding), /element/);
  const endless = `${REACT_IMPORT}import { interval } from 'rxjs';\nexport function A() { useEffect(() => { interval(5).subscribe(() => {}); }, []); return null; }`;
  assert.equal(only(endless, 'react-missing-cleanup')[0].contextualReason, undefined);
  const finite = `${REACT_IMPORT}import { of, first } from 'rxjs';\nexport function A() { useEffect(() => { of(1).pipe(first()).subscribe(() => {}); }, []); return null; }`;
  assert.deepEqual(only(finite, 'react-missing-cleanup'), []);
});

test('React effect teardown matches each listener, timer and fetch independently', () => {
  const source = (cleanup: string) => `${REACT_IMPORT}
export function Panel(onA: EventListener, onB: EventListener, flag: boolean) {
  useEffect(() => {
    window.addEventListener('a', onA, true);
    window.addEventListener('b', onB);
    const timer = setInterval(onA, 1000);
    const controller = new AbortController();
    fetch('/owned', {signal: controller.signal});
    fetch('/unowned');
    return () => {
      window.removeEventListener('a', onA, {capture:true});
      clearInterval(timer);
      controller.abort();
      ${cleanup}
    };
  }, [flag]);
}`;
  for (const cleanup of ['', "if (flag) window.removeEventListener('b', onB);"]) {
    const leaks = only(source(cleanup), 'react-missing-cleanup');
    assert.deepEqual(
      leaks.map((finding) => finding.node.getText()),
      ["window.addEventListener('b', onB)"],
    );
  }
  assert.equal(only(source("window.removeEventListener('b', onB);"), 'react-missing-cleanup').length, 0);
  assert.deepEqual(
    only(source(''), 'react-fetch-in-effect-no-abort').map((finding) => finding.node.getText()),
    ["fetch('/unowned')"],
  );
});

test('a conditional disposer must release the interval on either branch', () => {
  const effect = (alternative: string) => `${REACT_IMPORT}export function Panel(flag: boolean) {
    useEffect(() => { const id = setInterval(() => {}, 1);
      return flag ? () => clearInterval(id) : ${alternative};
    }, [flag]); }`;
  assert.equal(only(effect('undefined'), 'react-missing-cleanup').length, 1);
  assert.equal(only(effect('() => clearInterval(id)'), 'react-missing-cleanup').length, 0);
});

test('all reachable returns must dispose the timer using the actual timer API', () => {
  const found = (body: string) =>
    only(
      `${REACT_IMPORT} export function P(flag: boolean, other: {clearInterval(id:number):void}) {
    useEffect(() => { const id = setInterval(() => {}, 100); ${body} }, [flag]);
  }`,
      'react-missing-cleanup',
    );
  assert.deepEqual(found('return () => window.clearInterval(id);'), []);
  const timers = (body: string) => found(body).map((finding) => finding.node.getText());
  const timer = ['setInterval(() => {}, 100)'];
  assert.deepEqual(timers('return () => other.clearInterval(id);'), timer);
  assert.deepEqual(timers('const dispose = () => clearInterval(id); return () => dispose();'), []);
  assert.deepEqual(timers('const dispose = () => clearInterval(42); return () => dispose();'), timer);
  assert.deepEqual(timers('function dispose() { dispose(); } return () => dispose();'), timer);
  assert.deepEqual(found('return () => { if (flag) clearInterval(id); else window.clearInterval(id); };'), []);
  assert.deepEqual(found('if (flag) return () => clearInterval(id); return () => window.clearInterval(id);'), []);
  assert.deepEqual(timers('if (flag) return; return () => clearInterval(id);'), timer);
});

test('react-missing-cleanup accepts a returned cleanup inside a branch that registers several listeners', () => {
  const effect = (cleanup: string, extra = '') => `${REACT_IMPORT}
export function Panel(active: boolean, onMove: EventListener, onUp: EventListener) {
  useEffect(() => {
    if (active) {
      window.addEventListener('mousemove', onMove);
      ${extra}
      window.addEventListener('mouseup', onUp);
      return () => { ${cleanup} };
    }
  }, [active]);
}`;
  const both = "window.removeEventListener('mousemove', onMove); window.removeEventListener('mouseup', onUp);";
  assert.deepEqual(only(effect(both), 'react-missing-cleanup'), []);
  const names = (source: string) => only(source, 'react-missing-cleanup').map((finding) => finding.node.getText());
  assert.deepEqual(names(effect("window.removeEventListener('mouseup', onUp);")), [
    "window.addEventListener('mousemove', onMove)",
  ]);
  assert.equal(names(effect(both, 'prepare();')).length, 1);
});

test('react-missing-cleanup accepts a timer branch and a guarded release of an optional handle', () => {
  const branch = `${REACT_IMPORT}export function A(seconds: number, tick: () => void) {
    useEffect(() => {
      if (seconds > 0) {
        const timer = setInterval(tick, 1000);
        return () => clearInterval(timer);
      } else {
        tick();
      }
    }, [seconds]);
  }`;
  assert.deepEqual(only(branch, 'react-missing-cleanup'), []);
  const guarded = (guard: string) => `${REACT_IMPORT}export function A(on: boolean, flag: boolean, tick: () => void) {
    useEffect(() => {
      let timer: ReturnType<typeof setInterval> | undefined;
      if (on) timer = setInterval(tick, 1000);
      return () => { if (${guard}) clearInterval(timer); };
    }, [on]);
  }`;
  assert.deepEqual(only(guarded('timer'), 'react-missing-cleanup'), []);
  assert.deepEqual(only(guarded('timer !== undefined'), 'react-missing-cleanup'), []);
  assert.equal(only(guarded('flag'), 'react-missing-cleanup').length, 1);
  const earlyExit = `${REACT_IMPORT}export function A(on: boolean, tick: () => void) {
    const ref = { current: undefined as ReturnType<typeof setInterval> | undefined };
    useEffect(() => {
      ref.current = setInterval(tick, 1000);
      return () => { if (!ref.current) return; clearInterval(ref.current); };
    }, [on]);
  }`;
  assert.deepEqual(only(earlyExit, 'react-missing-cleanup'), []);
});

test('react-missing-cleanup matches capture options held in the same unchanged variable', () => {
  const effect = (
    removeOptions: string,
  ) => `${REACT_IMPORT}export function A(capture: boolean, other: boolean, on: EventListener) {
    useEffect(() => {
      document.addEventListener('pointerdown', on, { capture });
      return () => document.removeEventListener('pointerdown', on, ${removeOptions});
    }, [capture]);
  }`;
  assert.deepEqual(only(effect('{ capture }'), 'react-missing-cleanup'), []);
  assert.equal(only(effect('{ capture: other }'), 'react-missing-cleanup').length, 1);
  assert.equal(only(effect('true'), 'react-missing-cleanup').length, 1);
});

test('react-missing-cleanup marks a mount-only page load listener contextual', () => {
  const effect = (event: string, dependencies: string) =>
    `${REACT_IMPORT}export function A(on: EventListener) { useEffect(() => { window.addEventListener('${event}', on); }, ${dependencies}); return null; }`;
  assert.match(only(effect('load', '[]'), 'react-missing-cleanup')[0].contextualReason ?? '', /fires once/);
  assert.equal(only(effect('click', '[]'), 'react-missing-cleanup')[0].contextualReason, undefined);
  assert.equal(only(effect('load', '[on]'), 'react-missing-cleanup')[0].contextualReason, undefined);
});

test('react-fetch-in-effect-no-abort treats a mutation as contextual and honours a flag read through a wrapper', () => {
  const mutation = `${REACT_IMPORT}export function A(id: string) { useEffect(() => { fetch('/x', { method: 'POST' }).then(() => refresh()); }, [id]); return null; }`;
  assert.match(only(mutation, 'react-fetch-in-effect-no-abort')[0].contextualReason ?? '', /cancel the write/);
  const read = mutation.replace("{ method: 'POST' }", "{ method: 'GET' }");
  assert.equal(only(read, 'react-fetch-in-effect-no-abort')[0].contextualReason, undefined);
  const poll = (
    guard: string,
  ) => `${REACT_IMPORT}declare function tryCatch<T>(promise: Promise<T>): Promise<[unknown, T]>;
export function A(id: string, apply: (r: Response) => void) {
  useEffect(() => {
    let stopped = false;
    const poll = async () => {
      const [error, response] = await tryCatch(fetch('/s/' + id));
      ${guard}
      apply(response);
    };
    const timer = setInterval(() => void poll(), 1000);
    return () => { stopped = true; clearInterval(timer); };
  }, [id]);
}`;
  assert.deepEqual(only(poll('if (stopped || error) return;'), 'react-fetch-in-effect-no-abort'), []);
  assert.equal(only(poll('if (error) return;'), 'react-fetch-in-effect-no-abort').length, 1);
});

test('react-fetch-in-effect-no-abort is firm with dependencies and contextual with an empty array', () => {
  const withDeps = `${REACT_IMPORT}export function A(p: { id: string }) { useEffect(() => { fetch('/x/' + p.id); }, [p.id]); return null; }`;
  const once = `${REACT_IMPORT}export function A() { useEffect(() => { const load = async () => { await fetch('/x'); }; load(); }, []); return null; }`;
  assert.equal(only(withDeps, 'react-fetch-in-effect-no-abort')[0].contextualReason, undefined);
  const { contextualReason } = only(once, 'react-fetch-in-effect-no-abort')[0];
  assert.ok(contextualReason);
  assert.match(contextualReason, /once per mount/);
});

test('react-fetch-in-effect-no-abort accepts an AbortController, a signal option, or a cleanup', () => {
  const abort = `${REACT_IMPORT}export function A() { useEffect(() => { const c = new AbortController(); fetch('/x', { signal: c.signal }); return () => c.abort(); }, []); return null; }`;
  const signalOnly = `${REACT_IMPORT}export function A(s: AbortSignal) { useEffect(() => { fetch('/x', { signal: s }); }, []); return null; }`;
  const ignoreFlag = `${REACT_IMPORT}export function A() { useEffect(() => { let live = true; fetch('/x').then(() => { if (live) render(); }); return () => { live = false; }; }, []); return null; }`;
  const notBrowserFetch = `${REACT_IMPORT}const api = { fetch(url: string) {} };\nexport function A() { useEffect(() => { api.fetch('/x'); }, []); return null; }`;
  for (const source of [abort, signalOnly, ignoreFlag, notBrowserFetch]) {
    assert.deepEqual(only(source, 'react-fetch-in-effect-no-abort'), []);
  }
});

test('react-index-as-key reports the index key on the rendered item as contextual', () => {
  const found = only(
    'export function A(p: { rows: string[] }) { return <ul>{p.rows.map((row, index) => <li key={index}>{row}</li>)}</ul>; }',
    'react-index-as-key',
  );
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.match(requireContextualReason(found[0]), /never reorder/);
});

test('react-index-as-key ignores stable keys, static lists, and non-array map', () => {
  const stable =
    'export function A(p: { rows: { id: string }[] }) { return <ul>{p.rows.map((row, index) => <li key={row.id}>{index}</li>)}</ul>; }';
  const literal =
    "export function A() { return <ul>{['a', 'b'].map((row, index) => <li key={index}>{row}</li>)}</ul>; }";
  const constant =
    "const TABS = ['a', 'b'];\nexport function A() { return <ul>{TABS.map((row, index) => <li key={index}>{row}</li>)}</ul>; }";
  const notArray =
    "const stream = { map(callback: (value: string, index: number) => unknown) { return callback('a', 0); } };\nexport const A = stream.map((row, index) => <li key={index}>{row}</li>);";
  const nested =
    'export function A(p: { rows: { id: string }[] }) { return <ul>{p.rows.map((row, index) => <li key={row.id}><span key={index}>x</span></li>)}</ul>; }';
  for (const source of [stable, literal, constant, notArray, nested]) {
    assert.deepEqual(only(source, 'react-index-as-key'), []);
  }
});

test('react-inline-object-in-jsx-prop reports only for memoised components, as contextual', () => {
  const memoised = `${REACT_IMPORT}const Row = memo((p: { options: object }) => null);\nexport const A = () => <Row options={{ a: 1 }} />;`;
  const plain = 'const Row = (p: { options: object }) => null;\nexport const A = () => <Row options={{ a: 1 }} />;';
  const found = only(memoised, 'react-inline-object-in-jsx-prop');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.deepEqual(only(plain, 'react-inline-object-in-jsx-prop'), []);
});

const ANGULAR_HEAD =
  "import { Component } from '@angular/core';\nimport { Subject, interval, first } from 'rxjs';\nimport { HttpClient } from '@angular/common';\n";

function angular(source: string, ruleId = 'angular-subscribe-without-cleanup') {
  return only(source, ruleId, 'a.component.ts');
}

test('angular-subscribe-without-cleanup is firm for endless sources', () => {
  const source = `${ANGULAR_HEAD}@Component({})\nexport class A { events = new Subject<number>(); constructor() { this.events.subscribe(() => {}); interval(5).subscribe(() => {}); } }`;
  const found = angular(source);
  assert.equal(found.length, 2);
  assert.ok(found.every((finding: Finding) => finding.contextualReason === undefined));
});

test('angular-subscribe-without-cleanup stays quiet for HttpClient, completing operators, and ngOnDestroy', () => {
  const http = `${ANGULAR_HEAD}@Component({})\nexport class A { constructor(private http: HttpClient) { this.http.get('/x').subscribe(() => {}); } }`;
  const operator = `${ANGULAR_HEAD}@Component({})\nexport class A { constructor() { interval(5).pipe(first()).subscribe(() => {}); } }`;
  const destroyed = `${ANGULAR_HEAD}@Component({})\nexport class A { s = interval(5).subscribe(() => {}); ngOnDestroy() { this.s.unsubscribe(); } }`;
  for (const source of [http, operator, destroyed]) assert.deepEqual(angular(source), []);
});

test('Angular teardown covers only its subscription field or its emitting notifier', () => {
  const source = (cleanup: string) => `${ANGULAR_HEAD}import { Subject, takeUntil } from 'rxjs';
@Component({}) export class A {
  stop = new Subject<void>();
  first = interval(5).subscribe();
  second = interval(10).subscribe();
  constructor() { interval(15).pipe(takeUntil(this.stop)).subscribe(); }
  ngOnDestroy() { this.first.unsubscribe(); ${cleanup} }
}`;
  assert.deepEqual(
    angular(source('this.stop.complete(); const later = () => this.second.unsubscribe();')).map((finding) =>
      finding.node.getText(),
    ),
    ['interval(10).subscribe()', 'interval(15).pipe(takeUntil(this.stop)).subscribe()'],
  );
  assert.deepEqual(angular(source('this.stop.next(); return this.second.unsubscribe();')), []);
});

test('Angular subscription cleanup must cover the active inner stream', () => {
  const source = `${ANGULAR_HEAD}import { EMPTY, last, of as finite, switchMap, takeLast } from 'rxjs';
import { takeUntilDestroyed as untilDestroyed } from '@angular/core/rxjs-interop';
@Component({})
export class A {
  constructor() {
    interval(5).pipe(untilDestroyed(), switchMap(() => interval(1))).subscribe(() => {});
    interval(5).pipe(switchMap(() => interval(1)), untilDestroyed()).subscribe(() => {});
    interval(5).pipe(untilDestroyed()).pipe(switchMap(() => interval(1))).subscribe(() => {});
    interval(5).pipe(switchMap(() => interval(1))).pipe(untilDestroyed()).subscribe(() => {});
    interval(5).pipe(last()).subscribe(() => {});
    interval(5).pipe(takeLast(2)).subscribe(() => {});
    interval(5).pipe(takeLast(0)).subscribe(() => {});
    interval(5).pipe(takeLast(-1)).subscribe(() => {});
    interval(5).pipe(first(), switchMap(() => finite(1))).subscribe(() => {});
    interval(5).pipe(first()).pipe(switchMap(function () { return EMPTY; })).subscribe(() => {});
    interval(5).pipe(first(), switchMap(() => {
      if (Math.random() > 0.5) return finite(1);
      return interval(1);
    })).subscribe(() => {});
  }
}`;
  const found = angular(source);
  assert.deepEqual(
    found.map(({ node }) => node.getSourceFile().getLineAndCharacterOfPosition(node.getStart()).line + 1),
    [9, 11, 13, 14, 19],
  );
  assert.ok(found[0]?.contextualReason && found[1]?.contextualReason);
  assert.equal(found[2]?.contextualReason, undefined);
  assert.equal(found[3]?.contextualReason, undefined);
});

test('angular-subscribe-without-cleanup is contextual for unknown sources and ignores non-components', () => {
  const unknown = `${ANGULAR_HEAD}declare const route: { params: import('rxjs').Observable<string> };\n@Component({})\nexport class A { constructor() { route.params.subscribe(() => {}); } }`;
  const service = `${ANGULAR_HEAD}export class Plain { constructor() { interval(5).subscribe(() => {}); } }`;
  const { contextualReason } = angular(unknown)[0];
  assert.ok(contextualReason);
  assert.match(contextualReason, /complete/);
  assert.deepEqual(angular(service), []);
});

test('angular-default-change-detection is contextual and skips components that set a strategy', () => {
  const missing = `${ANGULAR_HEAD}@Component({ selector: 'x' })\nexport class A {}`;
  const set = `${ANGULAR_HEAD}@Component({ selector: 'x', changeDetection: 1 })\nexport class A {}`;
  const foreign = 'declare function Component(metadata: object): ClassDecorator;\n@Component({})\nexport class A {}';
  const mentionsZoneless = `${ANGULAR_HEAD}const provider = 'provideZonelessChangeDetection';\n@Component({})\nexport class A {}`;
  const found = angular(missing, 'angular-default-change-detection');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.match(requireContextualReason(found[0]), /mutated in place/);
  assert.equal(angular(mentionsZoneless, 'angular-default-change-detection').length, 1);
  for (const source of [set, foreign]) {
    assert.deepEqual(angular(source, 'angular-default-change-detection'), []);
  }
});

const zonelessRuleId = 'angular-default-change-detection';
const angularComponentFile = "import { Component } from '@angular/core';\n@Component({})\nexport class App {}";
const zonelessAngularPackages = {
  'node_modules/@angular/core/index.d.ts':
    'export declare function Component(metadata: object): ClassDecorator; export declare function provideZonelessChangeDetection(): unknown;',
  'node_modules/@angular/platform-browser/index.d.ts':
    'export declare function bootstrapApplication(component: unknown, config?: unknown): Promise<unknown>;',
};

function zonelessWarningLines(
  files: Readonly<Record<string, string>>,
  file: string,
  verbatimModuleSyntax = false,
): number[] {
  return findings(files[file], file, { ...zonelessAngularPackages, ...files }, verbatimModuleSyntax)
    .filter(({ ruleId }) => ruleId === zonelessRuleId)
    .map(({ node }) => node.getSourceFile().getLineAndCharacterOfPosition(node.getStart()).line + 1);
}

test('a resolved zoneless bootstrap applies only to the components its app imports', () => {
  const files = {
    'apps/zone-free/main.ts': `
      import { bootstrapApplication as start } from '@angular/platform-browser';
      import { App } from './app.js';
      import { appConfig } from './app.config.js';
      start(App, appConfig).catch(console.error);
    `,
    'apps/zone-free/app.config.ts': `
      import { provideZonelessChangeDetection as zoneless } from '@angular/core';
      export const appConfig = { providers: [zoneless()] };
    `,
    'apps/zone-based/main.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './app.js';
      bootstrapApplication(App);
    `,
    'apps/zone-free/app.ts':
      "import './child.js'; import '../../shared/icon.js'; import './barrel.js';\n" + angularComponentFile,
    'apps/zone-free/barrel.ts': "export { type App } from '../../shared/type-only.js';",
    'shared/type-only.ts': angularComponentFile,
    'apps/zone-free/child.ts': angularComponentFile,
    'apps/zone-based/app.ts':
      "export const routes = [{ path: 'icon', loadComponent: () => import('../../shared/icon.js').then(module => module.App) }];\n" +
      angularComponentFile,
    'shared/icon.ts': angularComponentFile,
  };
  for (const file of ['apps/zone-free/app.ts', 'apps/zone-free/child.ts'] as const)
    assert.deepEqual(zonelessWarningLines(files, file), [], file);
  assert.deepEqual(zonelessWarningLines(files, 'apps/zone-based/app.ts'), [3]);
  assert.deepEqual(zonelessWarningLines(files, 'shared/icon.ts'), [2]);
  assert.deepEqual(zonelessWarningLines(files, 'shared/type-only.ts'), [2]);
});

test('Angular ownership respects compiler import elision and verbatim runtime edges', () => {
  const files = {
    'zone-free/main.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideZonelessChangeDetection } from '@angular/core';
      import { App } from './app.js';
      bootstrapApplication(App, { providers: [provideZonelessChangeDetection()] });
    `,
    'zone-free/app.ts': `import '../shared.js'; import '../verbatim.js'; import '../reexported.js'; import '../declaration-type.js';\n${angularComponentFile}`,
    'zone-based/main.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './app.js';
      bootstrapApplication(App);
    `,
    'zone-based/app.ts': `
      import { App as Shared } from '../shared.js';
      import { type App as Verbatim } from '../verbatim.js';
      import './barrel.js';
      interface Data { shared: Shared; verbatim: Verbatim }
      ${angularComponentFile}
    `,
    'shared.ts': angularComponentFile,
    'verbatim.ts': angularComponentFile,
    'zone-based/barrel.ts': `
      export { type App } from '../reexported.js';
      export type { App as DeclarationType } from '../declaration-type.js';
    `,
    'reexported.ts': angularComponentFile,
    'declaration-type.ts': angularComponentFile,
  };
  for (const file of ['shared.ts', 'verbatim.ts', 'reexported.ts']) {
    assert.deepEqual(zonelessWarningLines(files, file), [], file);
    assert.deepEqual(zonelessWarningLines(files, file, true), [2], file);
  }
  assert.deepEqual(zonelessWarningLines(files, 'declaration-type.ts', true), []);
});

test('an invoked Angular bootstrap owns lazy routes from its configuration', () => {
  const files = {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './app.js';
      import { appConfig } from './app.config.js';
      void (async () => bootstrapApplication(App, appConfig))();
      void (() => () => bootstrapApplication(App))();
      function configureAnotherApp() {
        bootstrapApplication(App);
      }
    `,
    'app.config.ts': `
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { routes } from './routes.js';
      export const appConfig = { providers: [provideZonelessChangeDetection(), provideRouter(routes)] };
    `,
    'routes.ts': "export const routes = [{ path: 'view', loadComponent: () => import('./view.js') }];",
    'app.ts': angularComponentFile,
    'view.ts': angularComponentFile,
  };
  assert.deepEqual(zonelessWarningLines(files, 'view.ts'), []);
  assert.deepEqual(zonelessWarningLines(files, 'app.ts'), []);
});

test('an inline Angular configuration does not acquire the other app’s imports from a shared entry point', () => {
  const files = {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { App as ZonelessApp } from './zoneless-app.js';
      import { App as ZoneBasedApp } from './zone-based-app.js';
      import { routes } from './routes.js';
      function startZoneless() {
        bootstrapApplication(ZonelessApp, { providers: [provideZonelessChangeDetection(), provideRouter(routes)] });
      }
      startZoneless();
      bootstrapApplication(ZoneBasedApp, { providers: [] });
    `,
    'routes.ts': "export const routes = [{ path: 'view', loadComponent: () => import('./view.js') }];",
    'zoneless-app.ts': angularComponentFile,
    'zone-based-app.ts': angularComponentFile,
    'view.ts': angularComponentFile,
  };
  assert.deepEqual(zonelessWarningLines(files, 'view.ts'), []);
  assert.deepEqual(zonelessWarningLines(files, 'zoneless-app.ts'), []);
  assert.deepEqual(zonelessWarningLines(files, 'zone-based-app.ts'), [2]);
});

test('shared Angular configuration and route modules belong to the selected bootstrap only', () => {
  const files = {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'free-entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './free-app.js';
      import { freeConfig } from './configs.js';
      bootstrapApplication(App, freeConfig);
    `,
    'zone-entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideRouter } from '@angular/router';
      import { App } from './zone-app.js';
      import { zoneRoutes } from './routes.js';
      bootstrapApplication(App, { providers: [provideRouter(zoneRoutes)] });
    `,
    'configs.ts': `
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { freeRoutes, zoneRoutes } from './routes.js';
      export const freeConfig = { providers: [provideZonelessChangeDetection(), provideRouter(freeRoutes)] };
      export const zoneConfig = { providers: [provideRouter(zoneRoutes)] };
    `,
    'routes.ts': `
      export const freeRoutes = [{ path: 'free', loadComponent: () => import('./free-view.js') }];
      export const zoneRoutes = [{ path: 'zone', loadComponent: () => import('./zone-view.js') }];
    `,
    'free-app.ts': angularComponentFile,
    'zone-app.ts': angularComponentFile,
    'free-view.ts': angularComponentFile,
    'zone-view.ts': angularComponentFile,
  };
  assert.deepEqual(zonelessWarningLines(files, 'free-view.ts'), []);
  assert.deepEqual(zonelessWarningLines(files, 'zone-view.ts'), [2]);
  const imported = {
    ...files,
    'zone-entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './zone-app.js';
      import { zoneConfig } from './configs.js';
      bootstrapApplication(App, zoneConfig);
    `,
  };
  assert.deepEqual(zonelessWarningLines(imported, 'free-view.ts'), []);
  assert.deepEqual(zonelessWarningLines(imported, 'zone-view.ts'), [2]);
});

test('Angular configuration follows a lazy import chained through a callback', () => {
  const files = {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { App } from './app.js';
      bootstrapApplication(App, {
        providers: [provideZonelessChangeDetection(), provideRouter([
          { path: 'view', loadComponent: () => import('./main.js').then(module => module.makeView()) },
        ])],
      });
    `,
    'app.ts': angularComponentFile,
  };
  const view = angularComponentFile + '\nexport function makeView() { return App; }';
  assert.deepEqual(
    lint(view, { ...zonelessAngularPackages, ...files }).filter(({ ruleId }) => ruleId === zonelessRuleId),
    [],
  );
  assert.deepEqual(zonelessWarningLines(files, 'app.ts'), []);
});

test('Angular configuration follows only returned routes of an invoked factory', () => {
  const files = {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { App } from './app.js';
      import { config } from './config.js';
      bootstrapApplication(App, config);
    `,
    'config.ts': `
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { makeRoutes } from './routes.js';
      export const config = { providers: [provideZonelessChangeDetection(), provideRouter(makeRoutes())] };
    `,
    'routes.ts': `
      import { App as View } from './main.js';
      import { App as Unused } from './unused.js';
      export function makeRoutes() {
        function otherRoutes() { return [{ path: 'unused', component: Unused }]; }
        return [{ path: 'view', component: View }];
      }
    `,
    'app.ts': angularComponentFile,
    'unused.ts': angularComponentFile,
  };
  assert.deepEqual(
    lint(angularComponentFile, { ...zonelessAngularPackages, ...files }).filter(
      ({ ruleId }) => ruleId === zonelessRuleId,
    ),
    [],
  );
  assert.deepEqual(zonelessWarningLines({ ...files, 'main.ts': angularComponentFile }, 'unused.ts'), [2]);
});

function angularRouteFactoryProject(factory: string, args = ''): Readonly<Record<string, string>> {
  return {
    'node_modules/@angular/router/index.d.ts': 'export declare function provideRouter(routes: unknown): unknown;',
    'entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideZonelessChangeDetection } from '@angular/core';
      import { provideRouter } from '@angular/router';
      import { App } from './app.js';
      import { App as Explicit } from './explicit.js';
      import { makeRoutes } from './routes.js';
      bootstrapApplication(App, { providers: [provideZonelessChangeDetection(), provideRouter(makeRoutes(${args}))] });
    `,
    'app.ts': angularComponentFile,
    'explicit.ts': angularComponentFile,
    'unused.ts': angularComponentFile,
    'routes.ts': factory,
  };
}

test('Angular route factories use only the selected parameter defaults', () => {
  for (const body of ['routes', '{ return routes; }']) {
    const factory = `
      import { App as View } from './main.js';
      import { App as Unused } from './unused.js';
      export const makeRoutes = (routes = [{ component: View }], unused = [{ component: Unused }]) => ${body};
    `;
    const omitted = angularRouteFactoryProject(factory);
    const explicit = angularRouteFactoryProject(factory, '[{ component: Explicit }]');
    for (const [files, expected] of [
      [omitted, []],
      [explicit, [2]],
    ] as const) {
      const results = lint(angularComponentFile, { ...zonelessAngularPackages, ...files });
      assert.deepEqual(
        results.filter(({ ruleId }) => ruleId === zonelessRuleId).map(({ line }) => line),
        expected,
      );
    }
    assert.deepEqual(zonelessWarningLines({ ...omitted, 'main.ts': angularComponentFile }, 'unused.ts'), [2]);
    assert.deepEqual(zonelessWarningLines({ ...explicit, 'main.ts': angularComponentFile }, 'explicit.ts'), []);
  }
});

test('an overwritten route default does not give a zone-based app ownership', () => {
  const factory = `
    import { App as View } from './main.js';
    export function makeRoutes(routes = [{ component: View }]) {
      routes = [];
      return routes;
    }
  `;
  const zoneBased = angularRouteFactoryProject(factory);
  const files = {
    ...zonelessAngularPackages,
    ...zoneBased,
    'entry.ts': zoneBased['entry.ts'].replace('provideZonelessChangeDetection(), ', ''),
    'free-entry.ts': `
      import { bootstrapApplication } from '@angular/platform-browser';
      import { provideZonelessChangeDetection } from '@angular/core';
      import { App } from './free-app.js';
      bootstrapApplication(App, { providers: [provideZonelessChangeDetection()] });
    `,
    'free-app.ts': `import './main.js';\n${angularComponentFile}`,
  };
  const locations = (sourceFiles: Readonly<Record<string, string>>) =>
    lint(angularComponentFile, sourceFiles)
      .filter(({ ruleId }) => ruleId === zonelessRuleId)
      .map(({ line }) => line);
  assert.deepEqual(locations(files), []);
  assert.deepEqual(locations({ ...files, 'routes.ts': factory.replace('routes = [];', '') }), [2]);
  const shadowed = factory.replace('routes = [];', '{ let routes = 0; routes = 1; }');
  assert.deepEqual(locations({ ...files, 'routes.ts': shadowed }), [2]);
});

test('Angular configuration follows direct array appends only on the returned local routes', () => {
  const factory = `
    import { App as View } from './main.js';
    import { App as Unused } from './unused.js';
    export function makeRoutes() {
      const unused = [];
      unused.push({ component: Unused });
      const routes = [];
      routes.push({ path: 'view', component: View });
      return routes;
    }
  `;
  const appended = angularRouteFactoryProject(factory);
  const removed = angularRouteFactoryProject(factory.replace('return routes;', 'routes.pop(); return routes;'));
  for (const [files, expected] of [
    [appended, []],
    [removed, [2]],
  ] as const) {
    const results = lint(angularComponentFile, { ...zonelessAngularPackages, ...files });
    assert.deepEqual(
      results.filter(({ ruleId }) => ruleId === zonelessRuleId).map(({ line }) => line),
      expected,
    );
  }
  assert.deepEqual(zonelessWarningLines({ ...appended, 'main.ts': angularComponentFile }, 'unused.ts'), [2]);
});

test('Angular runtime edges reach a component on the selected compiler engine', () => {
  for (const zoneless of [false, true]) {
    const result = lint(angularComponentFile, {
      ...zonelessAngularPackages,
      'entry.ts': `
        import { bootstrapApplication } from '@angular/platform-browser';
        import { provideZonelessChangeDetection } from '@angular/core';
        import { App } from './app.js';
        bootstrapApplication(App, { providers: [${zoneless ? 'provideZonelessChangeDetection()' : ''}] });
      `,
      'app.ts': `import './routes.js';\n${angularComponentFile}`,
      'routes.ts': "export const routes = [{ path: 'view', loadComponent: () => import('./main.js') }];",
    });
    assert.deepEqual(
      result.filter(({ ruleId }) => ruleId === zonelessRuleId).map(({ line }) => line),
      zoneless ? [] : [2],
    );
  }
});

const ANGULAR_WITH_ENUM = {
  'node_modules/@angular/core/index.d.ts':
    'export declare function Component(metadata: object): ClassDecorator;\nexport declare enum ChangeDetectionStrategy { OnPush = 0, Default = 1 }',
};

function onPushFix(source: string): FixResult | undefined {
  const [finding] = only(source, 'angular-default-change-detection', 'a.component.ts', ANGULAR_WITH_ENUM);
  return siteFixes['angular-default-change-detection'](siteFixInput(finding));
}

function applyEdits(source: string, edits: TextEdit[]) {
  const descending = [...edits].sort((first, second) => second.start - first.start);
  return descending.reduce((text, edit) => text.slice(0, edit.start) + edit.text + text.slice(edit.end), source);
}

test('OnPush fix adds the property and the import and removes the finding', () => {
  const source = "import { Component } from '@angular/core';\n@Component({ selector: 'x' })\nexport class A {}\n";
  const fix = onPushFix(source);
  const edited = applyEdits(source, editsOf(fix));
  assert.match(edited, /import \{ Component, ChangeDetectionStrategy \} from/);
  assert.match(edited, /\{ changeDetection: ChangeDetectionStrategy\.OnPush, selector: 'x' \}/);
  assert.deepEqual(only(edited, 'angular-default-change-detection', 'a.component.ts', ANGULAR_WITH_ENUM), []);
});

test('OnPush fix reuses an existing import and handles empty metadata', () => {
  const source =
    "import { Component, ChangeDetectionStrategy } from '@angular/core';\n@Component({})\nexport class A {}\n";
  const fix = onPushFix(source);
  assert.equal(editsOf(fix).length, 1);
  const edited = applyEdits(source, editsOf(fix));
  assert.deepEqual(only(edited, 'angular-default-change-detection', 'a.component.ts', ANGULAR_WITH_ENUM), []);
});

test('OnPush fix offers nothing when the import cannot be edited', () => {
  const aliased =
    "import { Component, ChangeDetectionStrategy as Strategy } from '@angular/core';\n@Component({})\nexport class A {}\n";
  const typeOnly =
    "import type { ChangeDetectionStrategy } from '@angular/core';\nimport { Component } from '@angular/core';\n@Component({})\nexport class A {}\n";
  assert.equal(onPushFix(aliased), undefined);
  assert.equal(onPushFix(typeOnly), undefined);
});

test('vue-watch-missing-cleanup reports an unmatched window listener in onMounted', () => {
  const leaky =
    "import { onMounted } from 'vue';\nexport function setup() { onMounted(() => { window.addEventListener('resize', () => {}); }); }";
  assert.equal(only(leaky, 'vue-watch-missing-cleanup', 'setup.ts').length, 1);
});

test('vue-watch-missing-cleanup ignores empty teardown callbacks', () => {
  const cleaned =
    "import { onMounted, onUnmounted } from 'vue';\nexport function setup() { let timer: number; onMounted(() => { timer = setInterval(() => {}, 1); }); onUnmounted(() => clearInterval(timer)); }";
  const unrelated =
    'function onMounted(callback: () => void) { callback(); }\nexport function setup() { onMounted(() => { setInterval(() => {}, 1); }); }';
  assert.deepEqual(only(cleaned, 'vue-watch-missing-cleanup', 'setup.ts'), []);
  assert.deepEqual(only(unrelated, 'vue-watch-missing-cleanup', 'setup.ts'), []);
  for (const cleanup of ['onUnmounted(() => {});', 'onUnmounted(function () { ; });']) {
    const source = `import { onMounted, onUnmounted } from 'vue';
    export function setup() {
      onMounted(() => { setInterval(() => {}, 1); });
      ${cleanup}
    }`;
    const [warning] = only(source, 'vue-watch-missing-cleanup', 'setup.ts');
    assert.ok(warning);
    assert.equal(warning.node.getSourceFile().getLineAndCharacterOfPosition(warning.node.getStart()).line + 1, 3);
  }
});

test('Vue Composition API teardown must cover each resource started at mount', () => {
  const check = (cleanup: string, extra = '') =>
    only(
      `import { onMounted, onUnmounted } from 'vue';
    export function setup(other: number, stop: () => void) {
      let timer: number, second: number, active = true;
      onMounted(() => { timer = setInterval(() => {}, 1); ${extra} });
      onUnmounted(() => { ${cleanup} });
    }`,
      'vue-watch-missing-cleanup',
      'setup.ts',
    );
  assert.equal(check('active = false;').length, 1);
  assert.equal(check('clearInterval(other);').length, 1);
  assert.equal(check('clearInterval(42);').length, 1);
  assert.equal(check('window.removeEventListener("click", stop);').length, 1);
  assert.equal(check('clearInterval(timer);', 'second = setInterval(() => {}, 2);').length, 1);
  assert.deepEqual(check('clearInterval(timer); clearInterval(second);', 'second = setInterval(() => {}, 2);'), []);
  assert.deepEqual(check('clearInterval(timer);'), []);
  const listener = 'window.addEventListener("click", stop);';
  assert.equal(check('clearInterval(timer); window.removeEventListener("resize", stop);', listener).length, 1);
  assert.deepEqual(check('clearInterval(timer); window.removeEventListener("click", stop);', listener), []);
  assert.deepEqual(check('stop();'), []);
  assert.equal(check('const clearInterval = () => {}; clearInterval(timer);').length, 1);
  assert.equal(check('const fake = { clearInterval() {} }; fake.clearInterval(timer);').length, 1);
  assert.equal(check('const wrong = other; clearInterval(wrong);').length, 1);
  assert.deepEqual(check('const handle = timer; window.clearInterval(handle);'), []);
  assert.equal(check('clearInterval(timer);', 'timer = setInterval(() => {}, 2);').length, 1);
  assert.deepEqual(check('clearInterval(timer);', 'clearInterval(timer); timer = setInterval(() => {}, 2);'), []);
  assert.deepEqual(
    check('clearInterval(timer); const alias = stop; window.removeEventListener("click", alias);', listener),
    [],
  );
});

test('Vue ignores unregistered cleanup and distinguishes socket receivers', () => {
  const check = (cleanup: string) =>
    only(
      `import { onMounted, onUnmounted } from 'vue';
    export function setup() {
      let first: WebSocket, second: WebSocket;
      onMounted(() => { first = new WebSocket('a'); second = new WebSocket('b'); });
      onUnmounted(() => first.close());
      ${cleanup}
    }`,
      'vue-watch-missing-cleanup',
      'setup.ts',
    );
  assert.equal(check('').length, 1);
  assert.equal(check('function unused() { onUnmounted(() => second.close()); }').length, 1);
  assert.deepEqual(check('onUnmounted(() => second.close());'), []);
});

test('Vue follows invoked setup, mount and teardown helpers, skipping unreachable releases', () => {
  const check = (mounted: string, cleanup: string) =>
    only(
      `import { onMounted, onUnmounted } from 'vue';
      export function setup() {
        let timer: number;
        function start() { timer = setInterval(() => {}, 1000); }
        onMounted(() => { ${mounted} });
        ${cleanup}
      }`,
      'vue-watch-missing-cleanup',
      'setup.ts',
    );
  const stop = 'onUnmounted(() => clearInterval(timer));';
  const alternatives =
    'if (Math.random()) { timer = setInterval(() => {}, 1); } else { timer = setInterval(() => {}, 2); }';
  assert.equal(check(alternatives, stop).length, 0);
  assert.equal(check(alternatives, '').length, 1);
  const cases = 'switch (mode) { case 1: timer = setInterval(tick, 1); break; default: timer = setInterval(tick, 2); }';
  assert.equal(check(cases, stop).length, 0);
  assert.equal(check(cases.replace('break;', ''), stop).length, 1);
  assert.equal(check('start(); if (Math.random()) console.log("tick"); start();', stop).length, 1);
  assert.equal(check('start();', 'onUnmounted(() => { if (true) { return; } clearInterval(timer); });').length, 1);
  assert.equal(
    check('start();', 'onUnmounted(() => { if (done) return; else throw 1; clearInterval(timer); });').length,
    1,
  );
  assert.equal(
    check('start();', 'onUnmounted(() => { if (false) {} else throw 1; clearInterval(timer); });').length,
    1,
  );
  assert.equal(check('start();', '').length, 1);
  assert.equal(check('start(); start();', stop).length, 1);
  assert.equal(check('if (Math.random()) start(); start();', stop).length, 1);
  assert.equal(check('start(); if (Math.random()) { start(); }', stop).length, 1);
  assert.deepEqual(check('if (Math.random()) { start(); return; } start();', stop), []);
  assert.deepEqual(check('start(); clearInterval(timer); start();', stop), []);
  assert.deepEqual(check('if (Math.random()) start(); else start();', stop), []);
  assert.equal(check('const run = start; run();', '').length, 1);
  assert.equal(check('start();', 'if (false) ' + stop).length, 1);
  assert.equal(check('start();', 'onUnmounted(() => { if (false) clearInterval(timer); });').length, 1);
  assert.deepEqual(check('start();', 'onUnmounted(() => { if (timer) clearInterval(timer); });'), []);
  assert.equal(check('clearInterval(timer); start();', '').length, 1);
  assert.deepEqual(check('start(); clearInterval(timer);', ''), []);
  assert.equal(check('(() => start())();', '').length, 1);
  assert.deepEqual(check('start();', `function register() { ${stop} } register();`), []);
  assert.deepEqual(check('start();', `(() => { ${stop} })();`), []);
  assert.deepEqual(check('start();', 'onUnmounted(() => { const stop = () => clearInterval(timer); stop(); });'), []);
  assert.equal(check('start();', 'function stop() {} onUnmounted(stop);').length, 1);
  assert.deepEqual(check('start();', 'const stop = () => clearInterval(timer); onUnmounted(stop);'), []);
  assert.deepEqual(check('start();', 'onUnmounted(externalCleanup);'), []);
  for (const exit of ['return;', 'throw 1;']) {
    assert.equal(
      check('timer = setInterval(() => {}, 1000);', `onUnmounted(() => { ${exit} clearInterval(timer); });`).length,
      1,
    );
  }
  assert.equal(
    check('start();', 'onUnmounted(() => { function stop() { return; clearInterval(timer); } stop(); });').length,
    1,
  );
  assert.equal(
    check('timer = setInterval(() => {}, 1); timer = setInterval(() => {}, 2); clearInterval(timer);', stop).length,
    1,
  );
  assert.equal(
    check('let handle = setInterval(() => {}, 1); handle = setInterval(() => {}, 2); clearInterval(handle);', '')
      .length,
    1,
  );
});

test('Vue checks indexed handles and preserves the callback captured by a const alias', () => {
  const check = (mounted: string, cleanup: string) =>
    only(
      `import { onMounted, onUnmounted } from 'vue';
      export function setup() {
        let sockets: WebSocket[] = [], timers: number[] = [], first: WebSocket;
        let listener = () => {};
        const original = listener;
        onMounted(() => { ${mounted} });
        onUnmounted(() => { ${cleanup} });
      }`,
      'vue-watch-missing-cleanup',
      'setup.ts',
    );
  const indexed = 'sockets[0] = new WebSocket("a");';
  const close = 'sockets[0].close();';
  assert.equal(check(indexed + 'sockets[0] = new WebSocket("b");', close).length, 1);
  assert.equal(check(indexed, 'sockets[1].close();').length, 1);
  assert.deepEqual(check(indexed, close), []);
  assert.equal(check('timers[0] = setInterval(() => {}, 1);', 'clearInterval(timers[1]);').length, 1);
  assert.equal(check('first = new WebSocket("a");', 'close();').length, 1);
  assert.equal(check('first = new WebSocket("a"); first = new WebSocket("b");', 'first.close();').length, 1);
  assert.equal(
    check('first = new WebSocket("a"); const saved = first; first = new WebSocket("b"); saved.close();', '').length,
    1,
  );
  assert.deepEqual(
    check(
      'first = new WebSocket("a"); const saved = first; first = new WebSocket("b"); saved.close();',
      'first.close();',
    ),
    [],
  );
  assert.deepEqual(
    check('first = new WebSocket("a"); first.close(); first = new WebSocket("b");', 'first.close();'),
    [],
  );
  const spread = 'sockets = [...[], new WebSocket("a")];';
  assert.equal(check(spread, 'sockets[1].close();').length, 1);
  assert.deepEqual(check(spread, close), []);
  const array = 'sockets = [new WebSocket("a"), new WebSocket("b")];';
  assert.equal(check(array, close).length, 1);
  assert.deepEqual(check(array, close + 'sockets[1].close();'), []);
  const listen = 'window.addEventListener("click", original);';
  const remove = 'window.removeEventListener("click", listener);';
  assert.deepEqual(check(listen, remove), []);
  assert.equal(check(listen + 'listener = () => {};', remove).length, 1);
  assert.deepEqual(check(listen + 'listener = () => {};', 'window.removeEventListener("click", original);'), []);
  const changed = 'window.addEventListener("click", listener); listener = () => {};';
  assert.deepEqual(check(changed, 'window.removeEventListener("click", original);'), []);
  assert.equal(check(changed, 'const current = listener; window.removeEventListener("click", current);').length, 1);
  assert.equal(check(changed, remove).length, 1);
});

test('Vue Options lifecycle arrows capture lexical this instead of the component', () => {
  const check = (teardown: string) =>
    only(
      `import { defineComponent } from 'vue';
    export const component = defineComponent({
      mounted() { this.timer = setInterval(() => {}, 1); },
      ${teardown}
    });`,
      'vue-watch-missing-cleanup',
      'component.ts',
    );
  assert.equal(check('beforeUnmount: () => clearInterval(this.timer)').length, 1);
  assert.equal(check('beforeUnmount: (() => clearInterval(this.timer))').length, 1);
  assert.equal(check('beforeUnmount: function () { clearInterval(this.timer); }').length, 0);
  assert.equal(check('beforeUnmount() { const stop = () => clearInterval(this.timer); stop(); }').length, 0);
});

test('Vue Options teardown must match individual timer fields and listener callbacks', () => {
  const check = (mounted: string, cleanup: string) =>
    only(
      `import { defineComponent } from 'vue';
      export const component = defineComponent({
        mounted() { ${mounted} },
        beforeUnmount() { ${cleanup} }
      });`,
      'vue-watch-missing-cleanup',
      'component.ts',
    );
  const timers = 'this.first = setInterval(() => {}, 1); this.second = setInterval(() => {}, 2);';
  const clear = 'clearInterval(this.first);';
  assert.equal(check('this.first = setInterval(tick, 1); this.first = setInterval(tick, 2);', clear).length, 1);
  assert.equal(check('setInterval(() => {}, 1);', clear).length, 1);
  assert.equal(check(timers, clear).length, 1);
  assert.deepEqual(check(timers, clear + 'clearInterval(this.second);'), []);
  assert.equal(check('this.first = setInterval(() => {}, 1);', 'clearTimeout(this.other);').length, 1);
  assert.deepEqual(check('this.first = setInterval(() => {}, 1);', 'clearTimeout(this.first);'), []);
  const listeners = 'window.addEventListener("click", this.first); window.addEventListener("click", this.second);';
  const remove = 'window.removeEventListener("click", this.first);';
  assert.equal(check(listeners, remove).length, 1);
  assert.deepEqual(check(listeners, remove + 'window.removeEventListener("click", this.second);'), []);
});

test('vue-v-for-missing-key reports a keyless root h() and ignores keyed, nested, foreign, and opaque props', () => {
  const head = "import { h } from 'vue';\n";
  const keyless = `${head}export const render = (rows: string[]) => rows.map((row) => h('li', row));`;
  const keyed = `${head}export const render = (rows: string[]) => rows.map((row) => h('li', { key: row }, row));`;
  const nested = `${head}export const render = (rows: string[]) => rows.map((row) => h('li', { key: row }, [h('span', row)]));`;
  const opaque = `${head}export const render = (rows: string[], props: object) => rows.map((row) => h('li', props, row));`;
  const foreign =
    "function h(tag: string, children: string) { return tag + children; }\nexport const render = (rows: string[]) => rows.map((row) => h('li', row));";
  assert.equal(only(keyless, 'vue-v-for-missing-key', 'render.ts').length, 1);
  for (const source of [keyed, nested, opaque, foreign]) {
    assert.deepEqual(only(source, 'vue-v-for-missing-key', 'render.ts'), []);
  }
});

test('dom-layout-thrashing reports a layout read next to a DOM write in one loop', () => {
  const source =
    "export function resize(items: HTMLElement[]) { for (const item of items) { const w = item.offsetWidth; item.style.width = w + 1 + 'px'; } }";
  assert.equal(only(source, 'dom-layout-thrashing', 'layout.ts').length, 1);
});

test('dom-layout-thrashing makes a measured text binary probe contextual without hiding routine thrashing', async () => {
  const source = `export function locate(text: string, x: number, other: HTMLElement) {
    const probe = document.createElement('span');
    let lo = 0;
    let hi = text.length;
    let result = 0;
    while (lo <= hi) {
      const mid = Math.floor((lo + hi) / 2);
      probe.textContent = text.substring(0, mid);
      const measured = probe.getBoundingClientRect().width;
      if (measured <= x) {
        result = mid;
        lo = mid + 1;
      } else {
        hi = mid - 1;
      }
    }
    return result;
  }`;
  const halfOpen = source.replace('lo <= hi', 'lo < hi').replace('hi = mid - 1', 'hi = mid');
  const contextual = [
    source,
    source.replace('let lo = 0;\n    let hi = text.length;', 'let lo = 0, hi = text.length;'),
    source.replace('while (lo <= hi)', 'const setup = 12; while (lo <= hi)'),
    ...['offsetWidth', 'clientWidth', 'scrollWidth'].map((metric) =>
      source.replace('getBoundingClientRect().width', metric),
    ),
    halfOpen,
  ];
  const firm = [
    source.replace('lo = mid + 1', 'lo = mid'),
    source.replace('hi = mid - 1', 'hi = mid'),
    source.replace('measured <= x', 'mid <= x'),
    source.replace('probe.getBoundingClientRect()', 'other.getBoundingClientRect()'),
    source.replace('probe.getBoundingClientRect().width', 'other.offsetWidth'),
    source.replace('const measured', 'other.style.width = "1px"; const measured'),
    source.replace('let result = 0;', 'let result = 0; hi = Infinity;'),
    source.replace('let result = 0;', 'let result = 0; const setup = (hi = Infinity);'),
    source.replace('let result = 0;', 'let result = 0; const setup = other.offsetWidth;'),
  ];
  const cases = [
    ...contextual.map((code) => ({ code, expected: true })),
    ...firm.map((code) => ({ code, expected: false })),
  ];
  const native = process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../native-fixture.js') : undefined;

  function assertDiagnostic(findings: readonly Pick<NodeFinding, 'message' | 'contextualReason'>[], expected: boolean) {
    assert.equal(findings.length, 1);
    const [finding] = findings;
    if (expected) {
      assert.match(finding.contextualReason ?? '', /measurement selects the next/);
      assert.match(finding.message, /binary text search/i);
      assert.doesNotMatch(finding.message, /Batch all DOM reads/);
    } else {
      assert.equal(finding.contextualReason, undefined);
      assert.match(finding.message, /Batch all DOM reads/);
    }
  }

  for (const { code, expected } of cases) {
    assertDiagnostic(only(code, 'dom-layout-thrashing', 'layout.ts'), expected);
    native?.withNativeFixture(
      'layout.ts',
      { 'layout.ts': code },
      (program, file) => {
        const findings: Pick<NodeFinding, 'message' | 'contextualReason'>[] = [];
        const context = createRuleContext(program, {
          report(_node, rule, message, contextualReason) {
            if (rule === 'dom-layout-thrashing') findings.push({ message, contextualReason });
          },
        });
        checkFrontendFile(file, context);
        assertDiagnostic(findings, expected);
      },
      ['es2022', 'dom'],
    );
  }
});

test('dom-layout-thrashing reports a nested loop once and ignores non-DOM writes', () => {
  const nested =
    'export function f(rows: HTMLElement[][]) { for (const row of rows) { for (const el of row) { el.classList.add(String(el.clientHeight)); } } }';
  const collections =
    "export function f(items: HTMLElement[]) { const seen = new Set<number>(); for (const el of items) { seen.add(el.offsetWidth); 'a'.replace('a', 'b'); } }";
  const readsOnly =
    'export function f(items: HTMLElement[]) { let total = 0; for (const el of items) { total += el.offsetHeight; } return total; }';
  assert.equal(only(nested, 'dom-layout-thrashing', 'layout.ts').length, 1);
  assert.deepEqual(only(collections, 'dom-layout-thrashing', 'layout.ts'), []);
  assert.deepEqual(only(readsOnly, 'dom-layout-thrashing', 'layout.ts'), []);
});

test('dom-layout-thrashing counts getComputedStyle geometry reads and getPropertyValue', () => {
  const geometry =
    'export function f(items: HTMLElement[]) { for (const el of items) { const w = getComputedStyle(el).width; el.style.width = w; } }';
  const lookup =
    "export function f(items: HTMLElement[]) { for (const el of items) { const w = window.getComputedStyle(el).getPropertyValue('width'); el.classList.add(w); } }";
  assert.equal(only(geometry, 'dom-layout-thrashing', 'layout.ts').length, 1);
  assert.equal(only(lookup, 'dom-layout-thrashing', 'layout.ts').length, 1);
});

test('dom-layout-thrashing ignores bare getComputedStyle, non-geometry props, and local lookalikes', () => {
  const bare =
    'export function f(items: HTMLElement[]) { for (const el of items) { getComputedStyle(el); el.classList.add("a"); } }';
  const color =
    'export function f(items: HTMLElement[]) { for (const el of items) { const c = getComputedStyle(el).color; el.classList.add(c); } }';
  const local =
    'function getComputedStyle(el: HTMLElement) { return { width: el.id }; }\nexport function f(items: HTMLElement[]) { for (const el of items) { const w = getComputedStyle(el).width; el.classList.add(w); } }';
  assert.deepEqual(only(bare, 'dom-layout-thrashing', 'layout.ts'), []);
  assert.deepEqual(only(color, 'dom-layout-thrashing', 'layout.ts'), []);
  assert.deepEqual(only(local, 'dom-layout-thrashing', 'layout.ts'), []);
});

test('dom-listener-without-cleanup is contextual and skips top-level bootstrap, signals, and named handlers', () => {
  const inFunction = "export function init() { window.addEventListener('online', () => {}); }";
  const topLevel = "window.addEventListener('online', () => {});";
  const withSignal =
    "export function init(c: AbortController) { window.addEventListener('online', () => {}, { signal: c.signal }); }";
  const named = "export function init() { window.addEventListener('online', handler); }\nfunction handler() {}";
  const element = "export function init(el: HTMLElement) { el.addEventListener('click', () => {}); }";
  const found = only(inFunction, 'dom-listener-without-cleanup', 'init.ts');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.match(requireContextualReason(found[0]), /lifetime of the app/);
  for (const source of [topLevel, withSignal, named, element]) {
    assert.deepEqual(only(source, 'dom-listener-without-cleanup', 'init.ts'), []);
  }
});

test('dom-listener-without-cleanup leaves effect listeners to react-missing-cleanup', () => {
  const source = `${REACT_IMPORT}export function A() { useEffect(() => { window.addEventListener('keydown', () => {}); }, []); return null; }`;
  assert.deepEqual(only(source, 'dom-listener-without-cleanup'), []);
  assert.equal(only(source, 'react-missing-cleanup').length, 1);
});

test('dom-unthrottled-scroll-resize is firm when the handler measures layout', () => {
  const source =
    "window.addEventListener('scroll', () => { document.body.style.top = document.body.scrollTop + 'px'; });";
  const found = only(source, 'dom-unthrottled-scroll-resize', 'scroll.ts');
  assert.equal(found.length, 1);
  assert.equal(found[0].contextualReason, undefined);
});

test('dom-unthrottled-scroll-resize is contextual for cheap or unseen handlers', () => {
  const cheap = "let y = 0;\nwindow.addEventListener('scroll', () => { y = 1; });";
  const imported = "import { onScroll } from './other';\nwindow.addEventListener('scroll', onScroll);";
  const { contextualReason } = only(cheap, 'dom-unthrottled-scroll-resize', 'scroll.ts')[0];
  assert.ok(contextualReason);
  assert.match(contextualReason, /cheap/);
  const unseen = only(imported, 'dom-unthrottled-scroll-resize', 'scroll.ts', {
    'other.ts': 'export function onScroll() {}',
  });
  assert.ok(unseen.length <= 1);
});

test('dom-unthrottled-scroll-resize skips wrapped, scheduled, passive, and non-DOM listeners', () => {
  const wrapped =
    "declare function throttle<T>(fn: T): T;\nwindow.addEventListener('resize', throttle(() => { document.body.scrollTop; }));";
  const wrappedVariable =
    "declare function debounce<T>(fn: T): T;\nconst onResize = debounce(() => {});\nwindow.addEventListener('resize', onResize);";
  const scheduled =
    "window.addEventListener('scroll', () => { requestAnimationFrame(() => { document.body.scrollTop; }); });";
  const passive = "window.addEventListener('wheel', () => { document.body.scrollTop; }, { passive: true });";
  const emitter =
    "declare const bus: { addEventListener(name: string, handler: () => void): void };\nbus.addEventListener('scroll', () => {});";
  for (const source of [wrapped, wrappedVariable, scheduled, passive, emitter]) {
    assert.deepEqual(only(source, 'dom-unthrottled-scroll-resize', 'scroll.ts'), []);
  }
});

function passiveFixFor(source: string): FixResult | undefined {
  const [finding] = only(source, 'dom-unthrottled-scroll-resize', 'scroll.ts');
  return siteFixes['dom-unthrottled-scroll-resize'](siteFixInput(finding));
}

test('passive fix adds the option for wheel handlers without preventDefault and removes the finding', () => {
  const source = "window.addEventListener('wheel', () => { document.body.scrollTop; });";
  const edits = editsOf(passiveFixFor(source));
  const edited = source.slice(0, edits[0].start) + edits[0].text + source.slice(edits[0].end);
  assert.match(edited, /\}, \{ passive: true \}\);/);
  assert.deepEqual(only(edited, 'dom-unthrottled-scroll-resize', 'scroll.ts'), []);
});

test('passive fix also covers touchstart handlers without preventDefault', () => {
  const source = "window.addEventListener('touchstart', () => { document.body.scrollTop; });";
  const edits = editsOf(passiveFixFor(source));
  assert.equal(edits[0].text, ', { passive: true }');
  assert.deepEqual(only(applyEdits(source, edits), 'dom-unthrottled-scroll-resize', 'scroll.ts'), []);
});

test('passive fix declines scroll, preventDefault handlers, and named handlers', () => {
  assert.equal(passiveFixFor("window.addEventListener('scroll', () => { document.body.scrollTop; });"), undefined);
  assert.equal(
    passiveFixFor("window.addEventListener('wheel', (event) => { event.preventDefault(); document.body.scrollTop; });"),
    undefined,
  );
  assert.equal(
    passiveFixFor("function h() { document.body.scrollTop; }\nwindow.addEventListener('wheel', h);"),
    undefined,
  );
});

test('passive fix declines an inline handler that hands its event to other code', () => {
  const zoom = 'declare function zoomOnWheel(event: WheelEvent): void;\n';
  assert.equal(
    passiveFixFor(
      `${zoom}window.addEventListener('wheel', (event) => { document.body.scrollTop; zoomOnWheel(event); });`,
    ),
    undefined,
  );
  assert.equal(
    passiveFixFor(
      `${zoom}window.addEventListener('wheel', function (event) { document.body.scrollTop; const last = event; zoomOnWheel(last); });`,
    ),
    undefined,
  );
  assert.ok(passiveFixFor("window.addEventListener('wheel', (event) => { document.body.scrollTop = event.deltaY; });"));
});

test('passive fix looks past a `this` parameter and treats `arguments` as handing the event on', () => {
  const zoom = 'declare function zoomOnWheel(event: WheelEvent): void;\n';
  assert.equal(
    passiveFixFor(
      `${zoom}window.addEventListener('wheel', function (this: Window, event: WheelEvent) { document.body.scrollTop; zoomOnWheel(event); });`,
    ),
    undefined,
  );
  assert.equal(
    passiveFixFor(
      `${zoom}window.addEventListener('wheel', function () { document.body.scrollTop; zoomOnWheel(arguments[0]); });`,
    ),
    undefined,
  );
  assert.ok(
    passiveFixFor(
      "window.addEventListener('wheel', function (this: Window, event: WheelEvent) { document.body.scrollTop = event.deltaY; });",
    ),
  );
});

test('frontend-barrel-heavy-import reports lodash and moment in client modules only', () => {
  const client =
    "import _ from 'lodash';\nimport moment from 'moment';\nexport const A = () => <div>{String(_.debounce)}{String(moment)}</div>;";
  const server = "import _ from 'lodash';\nexport const x = _.debounce;";
  assert.equal(only(client, 'frontend-barrel-heavy-import').length, 2);
  assert.deepEqual(only(server, 'frontend-barrel-heavy-import', 'server.ts'), []);
});

test('frontend-barrel-heavy-import treats a framework import as client evidence and named lodash as contextual', () => {
  const source =
    "import { Component } from '@angular/core';\nimport { debounce } from 'lodash';\nexport const x = [Component, debounce];";
  const found = only(source, 'frontend-barrel-heavy-import', 'widget.ts');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('type-only named imports are never classified as runtime barrels', () => {
  const findings = only(
    "import {type DebouncedFunc} from 'lodash'; export type Callback = DebouncedFunc;",
    'frontend-barrel-heavy-import',
    'client.tsx',
  );
  assert.deepEqual(findings, []);
});

test('frontend-barrel-heavy-import skips type-only imports, subpaths, and date-fns', () => {
  const source =
    "import type _ from 'lodash';\nimport debounce from 'lodash/debounce';\nimport * as dateFns from 'date-fns';\nexport const A = () => <div>{String(debounce)}{String(dateFns)}</div>;";
  assert.deepEqual(only(source, 'frontend-barrel-heavy-import'), []);
});

test('frontend-barrel-heavy-import reports Font Awesome namespace imports as firm findings', () => {
  const source =
    "import * as solid from '@fortawesome/free-solid-svg-icons';\nimport * as brands from '@fortawesome/free-brands-svg-icons';\nexport const A = () => <div>{String(solid)}{String(brands)}</div>;";
  const found = only(source, 'frontend-barrel-heavy-import');
  assert.equal(found.length, 2);
  assert.ok(found.every((finding: Finding) => !finding.contextualReason));
});

test('frontend-barrel-heavy-import skips named Font Awesome imports', () => {
  const source =
    "import { faUser } from '@fortawesome/free-solid-svg-icons';\nexport const A = () => <div>{String(faUser)}</div>;";
  assert.deepEqual(only(source, 'frontend-barrel-heavy-import'), []);
});

test('frontend-barrel-heavy-import reports named root MUI icon imports as contextual', () => {
  const source = "import { Delete } from '@mui/icons-material';\nexport const A = () => <div>{String(Delete)}</div>;";
  const found = only(source, 'frontend-barrel-heavy-import');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.match(requireContextualReason(found[0]), /path imports/);
});

test('frontend-barrel-heavy-import skips MUI icon subpath imports', () => {
  const source =
    "import Delete from '@mui/icons-material/Delete';\nexport const A = () => <div>{String(Delete)}</div>;";
  assert.deepEqual(only(source, 'frontend-barrel-heavy-import'), []);
});

test('rules skip test sources', () => {
  const source = "export function init() { window.addEventListener('online', () => {}); }";
  assert.deepEqual(findings(source, 'init.test.ts'), []);
});

test('react-component-defined-in-component reports a nested component rendered as an element', () => {
  const declaration = 'export function List() { const Row = () => <li />; return <ul><Row /></ul>; }';
  const functionForm = 'export function List() { function Row() { return <li />; } return <ul><Row /></ul>; }';
  const wrapped = 'export const List = memo(() => { const Row = () => <li />; return <Row />; });';
  for (const source of [declaration, functionForm, wrapped]) {
    assert.equal(only(`${REACT_IMPORT}${source}`, 'react-component-defined-in-component').length, 1);
  }
});

test('react-component-defined-in-component ignores helpers, render props, module scope and unrendered components', () => {
  const lowercaseHelper = 'export function List() { const row = () => <li />; return <ul>{row()}</ul>; }';
  const renderProp =
    'export function List(p: { render: (n: () => unknown) => unknown }) { return p.render(() => <li />); }';
  const moduleScope = 'const Row = () => <li />;\nexport function List() { return <Row />; }';
  const calledAsFunction = 'export function List() { const Row = () => <li />; return <ul>{Row()}</ul>; }';
  const insideCallback =
    'export function List(p: { rows: string[] }) { return <ul>{p.rows.map((r) => { const Cell = () => <li />; return <Cell />; })}</ul>; }';
  const notComponentOuter = 'export function build() { const Row = () => <li />; return <Row />; }';
  const shadowed = 'const Row = () => <li />;\nexport function List() { const Other = () => <i />; return <Row />; }';
  for (const source of [
    lowercaseHelper,
    renderProp,
    moduleScope,
    calledAsFunction,
    insideCallback,
    notComponentOuter,
    shadowed,
  ]) {
    assert.deepEqual(only(source, 'react-component-defined-in-component'), []);
  }
});

test('angular-ngfor-missing-trackby reports an inline template loop without trackBy', () => {
  const source = `import { Component } from '@angular/core';
@Component({ selector: 'x', template: '<li *ngFor="let item of items">{{ item }}</li><li *ngFor="let a of more">{{ a }}</li>' })
export class X { items: string[] = []; more: string[] = []; }`;
  const found = only(source, 'angular-ngfor-missing-trackby', 'x.ts');
  assert.equal(found.length, 1);
  assert.match(found[0].message, /and 1 more/);
});

test('angular-ngfor-missing-trackby ignores trackBy, literal arrays, @for blocks and other decorators', () => {
  const header = "import { Component } from '@angular/core';\n";
  const templates = [
    `'<li *ngFor="let item of items; trackBy: byId">x</li>'`,
    `'<li *ngFor="let item of [1, 2, 3]">x</li>'`,
    `'@for (item of items; track item.id) { <li>x</li> }'`,
    `'<li>plain</li>'`,
  ];
  for (const template of templates) {
    const source = `${header}@Component({ selector: 'x', template: ${template} })\nexport class X {}`;
    assert.deepEqual(only(source, 'angular-ngfor-missing-trackby', 'x.ts'), []);
  }
  const foreign = `function Component(metadata: object): ClassDecorator { return () => {}; }\n@Component({ template: '<li *ngFor="let i of items">x</li>' })\nexport class X {}`;
  assert.deepEqual(only(foreign, 'angular-ngfor-missing-trackby', 'x.ts'), []);
});

test('angular-ngfor-missing-trackby reads a templateUrl html file', () => {
  // The scanned source lives in the helpers' virtual project folder, so the template goes beside it.
  const directory = packagePath('test/performance/virtual-project');
  const templateFile = path.join(directory, 'ngfor-fixture.component.html');
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(templateFile, '<li *ngFor="let item of items">{{ item }}</li>');
  try {
    const source = `import { Component } from '@angular/core';
@Component({ selector: 'x', templateUrl: './ngfor-fixture.component.html' })
export class X {}`;
    assert.equal(only(source, 'angular-ngfor-missing-trackby', 'ngfor-fixture.ts').length, 1);
  } finally {
    fs.rmSync(templateFile, { force: true });
  }
});

test('react-component-defined-in-component sees wrapped components and JSX returned through fallbacks and lists', () => {
  const memoized = 'export function List() { const Row = memo(() => <li />); return <Row />; }';
  const nullish = 'export function List(p: { o?: unknown }) { const Row = () => <li />; return p.o ?? <Row />; }';
  const fallback = 'export function List(p: { o?: unknown }) { const Row = () => <li />; return p.o || <Row />; }';
  const mapped =
    'export function List(p: { n: number[] }) { const Row = () => <li />; return p.n.map(() => <Row />); }';
  for (const source of [memoized, nullish, fallback, mapped]) {
    assert.equal(only(`${REACT_IMPORT}${source}`, 'react-component-defined-in-component').length, 1);
  }
});

test('react-component-defined-in-component does not treat a map callback assigned to a capitalised name as a component', () => {
  const source =
    'export function List(p: { rows: string[] }) { const Rows = p.rows.map(() => { const Cell = () => <li />; return <Cell />; }); return <ul>{Rows}</ul>; }';
  assert.deepEqual(only(source, 'react-component-defined-in-component'), []);
});

test('angular-ngfor-missing-trackby ignores commented loops and reports property names, spreads and object arrays', () => {
  const header = "import { Component } from '@angular/core';\n";
  const reported = [
    `'<li *ngFor="let item of model.trackBy">x</li>'`,
    `'<li *ngFor="let item of [...items]">x</li>'`,
    `'<li *ngFor="let item of [{ id: 1 }]">x</li>'`,
  ];
  for (const template of reported) {
    const source = `${header}@Component({ selector: 'x', template: ${template} })\nexport class X {}`;
    assert.equal(only(source, 'angular-ngfor-missing-trackby', 'x.ts').length, 1, template);
  }
  const commented = `'<!-- <li *ngFor="let item of items">x</li> -->'`;
  const source = `${header}@Component({ selector: 'x', template: ${commented} })\nexport class X {}`;
  assert.deepEqual(only(source, 'angular-ngfor-missing-trackby', 'x.ts'), []);
});

test('angular-ngfor-missing-trackby names the html file and ignores a templateUrl with no untracked loop or an absolute path', () => {
  const directory = packagePath('test/performance/virtual-project');
  const templateFile = path.join(directory, 'ngfor-clean.component.html');
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(templateFile, '<li *ngFor="let item of items; trackBy: byId">{{ item }}</li>');
  try {
    const component = (url: string) => `import { Component } from '@angular/core';
@Component({ selector: 'x', templateUrl: ${JSON.stringify(url)} })
export class X {}`;
    assert.deepEqual(only(component('./ngfor-clean.component.html'), 'angular-ngfor-missing-trackby', 'clean.ts'), []);
    assert.deepEqual(only(component(templateFile), 'angular-ngfor-missing-trackby', 'clean.ts'), []);
    assert.deepEqual(only(component('//host/share/x.html'), 'angular-ngfor-missing-trackby', 'clean.ts'), []);
  } finally {
    fs.rmSync(templateFile, { force: true });
  }
});

test('react-component-defined-in-component sees a null-rendering nested component and JSX returned through a local', () => {
  const nullRendering =
    'export function List() { const Observer = () => { useEffect(() => {}, []); return null; }; return <Observer />; }';
  const viaLocal = 'export function List() { const Row = () => <li />; const content = <Row />; return content; }';
  for (const source of [nullRendering, viaLocal]) {
    assert.equal(only(`${REACT_IMPORT}${source}`, 'react-component-defined-in-component').length, 1);
  }
  const helperOuter = 'export function build() { const Row = () => <li />; const content = <Row />; return content; }';
  const unrenderedNull = 'export function List() { const Observer = () => null; return <ul />; }';
  const shadowedLocal =
    'export function List() { const Row = () => <li />; const content = null; { const content = <Row />; } return content; }';
  for (const source of [helperOuter, unrenderedNull, shadowedLocal]) {
    assert.deepEqual(only(`${REACT_IMPORT}${source}`, 'react-component-defined-in-component'), []);
  }
});

test('angular-ngfor-missing-trackby reports a literal array extended with dynamic items and an unterminated comment tail', () => {
  const header = "import { Component } from '@angular/core';\n";
  const concatenated = `'<li *ngFor="let item of [1].concat(items)">x</li>'`;
  const concatSource = `${header}@Component({ selector: 'x', template: ${concatenated} })\nexport class X {}`;
  assert.equal(only(concatSource, 'angular-ngfor-missing-trackby', 'x.ts').length, 1);
  const aliasedLiteral = `'<li *ngFor="let item of [1,2,3] as items">x</li>'`;
  const aliasSource = `${header}@Component({ selector: 'x', template: ${aliasedLiteral} })
export class X {}`;
  assert.deepEqual(only(aliasSource, 'angular-ngfor-missing-trackby', 'x.ts'), []);
  const unterminated = `'<!-- <li *ngFor="let item of items">x</li>'`;
  const tailSource = `${header}@Component({ selector: 'x', template: ${unterminated} })\nexport class X {}`;
  assert.deepEqual(only(tailSource, 'angular-ngfor-missing-trackby', 'x.ts'), []);
});

test('barrel import reasons are package-specific and type-only MUI imports stay quiet', () => {
  const source =
    "import { unix } from 'moment';\nimport * as icons from '@mui/icons-material';\nimport { type Icon } from '@mui/icons-material';\nexport const Panel = () => <div>{String(unix)}{String(icons)}</div>;";
  const found = only(source, 'frontend-barrel-heavy-import');
  assert.deepEqual(
    found.map((finding) => [finding.node.getText(), finding.contextualReason]),
    [
      ["import { unix } from 'moment';", undefined],
      ["import * as icons from '@mui/icons-material';", undefined],
    ],
  );
  assert.deepEqual(
    found.map(({ node }) => {
      const { line, character } = node.getSourceFile().getLineAndCharacterOfPosition(node.getStart());
      return [line + 1, character + 1];
    }),
    [
      [1, 1],
      [2, 1],
    ],
  );
});

test('Angular field-presence guards, composite subscriptions and replaying notifiers have distinct lifetimes', () => {
  const source = (destroy: string) =>
    ANGULAR_HEAD +
    `import { Subscription, BehaviorSubject, takeUntil } from 'rxjs';
@Component({}) class Example {
  children = new Subscription();
  stop = new BehaviorSubject(false);
  one = interval(1).subscribe();
  two = interval(2).subscribe();
  constructor() {
    this.children.add(interval(3).subscribe());
    interval(4).pipe(takeUntil(this.stop)).subscribe();
  }
  ngOnDestroy() { ${destroy} }
}`;
  const warnings = (body: string) => angular(source(body)).map((finding) => finding.node.getText());
  assert.deepEqual(
    warnings(
      'if (this.one) this.one.unsubscribe(); this.children.unsubscribe(); if (!this.two) return; this.two.unsubscribe();',
    ),
    [],
  );
  assert.deepEqual(
    warnings('if (!this.one) return; this.one.unsubscribe(); this.two.unsubscribe(); this.children.unsubscribe();'),
    ['interval(2).subscribe()', 'interval(3).subscribe()'],
  );
  assert.deepEqual(warnings('this.one.unsubscribe(); this.two.unsubscribe();'), ['interval(3).subscribe()']);
  assert.deepEqual(
    warnings('this.one && this.one.unsubscribe(); this.two.unsubscribe(); this.children.unsubscribe();'),
    [],
  );
  assert.deepEqual(
    warnings('this.two && this.one.unsubscribe(); this.two.unsubscribe(); this.children.unsubscribe();'),
    ['interval(1).subscribe()'],
  );
});

test('react-missing-cleanup matches a release of a handle kept in a ref, a later assignment or a cast', () => {
  const lines = (body: string) =>
    only(
      `${REACT_IMPORT}declare const timerRef: { current: number | undefined };
declare const ws: { current: WebSocket | null };
declare function tick(): void;
export function A(u: string) { useEffect(() => { ${body} }, []); return null; }`,
      'react-missing-cleanup',
    ).map((finding) => finding.node.getText());
  assert.deepEqual(
    lines('timerRef.current = window.setInterval(tick, 1000); return () => window.clearInterval(timerRef.current);'),
    [],
  );
  assert.deepEqual(
    lines('let timer: number; timer = window.setInterval(tick, 1000); return () => clearInterval(timer);'),
    [],
  );
  assert.deepEqual(
    lines('const timer = window.setInterval(tick, 1000) as unknown as number; return () => clearInterval(timer);'),
    [],
  );
  assert.deepEqual(lines('ws.current = new WebSocket(u); return () => ws.current?.close();'), []);
  assert.deepEqual(lines('timerRef.current = window.setInterval(tick, 1000); return () => clearInterval(0);'), [
    'window.setInterval(tick, 1000)',
  ]);
  assert.deepEqual(lines('ws.current = new WebSocket(u); return () => { ws.current = null; };'), ['new WebSocket(u)']);
});

test('react-fetch-in-effect-no-abort accepts a stale flag read after an awaited response and an options variable', () => {
  const effect = (body: string) =>
    only(
      `${REACT_IMPORT}declare function setData(value: unknown): void;
export function A(url: string, shared: RequestInit) { useEffect(() => { ${body} }, [url]); return null; }`,
      'react-fetch-in-effect-no-abort',
    ).length;
  const awaited =
    'let ignore = false; async function load() { const response = await fetch(url); const json = await response.json(); if (!ignore) setData(json); } load(); return () => { ignore = true; };';
  const readBefore =
    'let ignore = false; async function load() { if (ignore) return; const response = await fetch(url); setData(await response.json()); } load(); return () => { ignore = true; };';
  assert.equal(effect(awaited), 0);
  assert.equal(effect(readBefore), 1);
  assert.equal(
    effect(
      'const controller = new AbortController(); const options = { signal: controller.signal }; fetch(url, options); return () => controller.abort();',
    ),
    0,
  );
  assert.equal(effect("const options = { method: 'GET' }; fetch(url, options);"), 1);
  assert.equal(effect('fetch(url, shared);'), 0);
  assert.equal(effect('fetch(url, undefined);'), 1);
});

test('dom-layout-thrashing reads the loop condition and incrementor as well as the body', () => {
  const shrink = `export function fit(el: HTMLElement) {
  let size = 40;
  while (el.scrollWidth > el.clientWidth) { size--; el.style.fontSize = size + 'px'; }
}`;
  const grow = `export function grow(el: HTMLElement, limit: number) {
  for (let step = 0; el.offsetHeight < limit; step++) { el.style.height = step + 'px'; }
}`;
  const once = `export function each(el: HTMLElement, items: string[][]) {
  for (const item of el.offsetWidth > 0 ? items : []) { el.className = item.join(' '); }
}`;
  assert.deepEqual(
    only(shrink, 'dom-layout-thrashing', 'fit.ts').map((finding) => finding.node.getText()),
    ['el.scrollWidth'],
  );
  assert.deepEqual(
    only(grow, 'dom-layout-thrashing', 'grow.ts').map((finding) => finding.node.getText()),
    ['el.offsetHeight'],
  );
  assert.deepEqual(only(once, 'dom-layout-thrashing', 'once.ts'), []);
});
