import { test } from 'node:test';
import assert from 'node:assert/strict';
import ts from 'typescript';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as frontend from '../../lib/security/exposure/frontend-security.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const probe = {
  checks: {
    BinaryExpression: [frontend.checkAssignment],
    CallExpression: [frontend.checkCall],
    JsxAttribute: [frontend.checkJsxAttribute],
  },
};
const analyzeFile = createAnalyzer([probe]);
const compilerOptions = { lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'], jsx: ts.JsxEmit.Preserve };

const angularCore = {
  'node_modules/@angular/core/index.d.ts': [
    'export declare class ElementRef<T = any> { nativeElement: T; constructor(nativeElement: T); }',
    'export declare abstract class Renderer2 { abstract setProperty(el: any, name: string, value: any): void; }',
    'export declare function HostListener(eventName: string, args?: string[]): MethodDecorator;',
    'export declare function inject<T>(token: abstract new (...args: any[]) => T): T;',
  ].join('\n'),
};
const dompurify = {
  'node_modules/dompurify/index.d.ts':
    'declare const DOMPurify: { sanitize(html: string): string }; export default DOMPurify;',
};
const jsxTypes = {
  'node_modules/@types/react/index.d.ts':
    'declare global { namespace JSX { interface IntrinsicElements { [name: string]: any } } }\nexport {};',
};

function findingsOf(ruleId: string, source: string, files: Record<string, string> = {}, fileName = 'main.ts') {
  return withProgram(
    fileName === 'main.ts' ? source : '',
    { ...(fileName === 'main.ts' ? {} : { [fileName]: source }), ...files },
    (program: ProgramAdapter) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program
        .getSourceFiles()
        .find((file) => file.fileName.replaceAll('\\', '/').endsWith(`/${fileName}`));
      assert.ok(sourceFile);
      return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId);
    },
    compilerOptions,
  );
}

const defaultFindingsOf = (...args: Parameters<typeof findingsOf>) =>
  findingsOf(...args).filter((finding) => !finding.contextualReason);

const angularView = (body: string, members = 'constructor(private host: ElementRef, private renderer: Renderer2) {}') =>
  `import { ElementRef, Renderer2, inject } from '@angular/core';\nimport DOMPurify from 'dompurify';\nexport class View {\n${members}\nrender() {\n${body}\n}\n}`;

test('dom-xss-sink: Angular ElementRef.nativeElement and Renderer2.setProperty HTML writes', () => {
  const body = [
    'this.host.nativeElement.innerHTML = location.hash;',
    'const element = this.host.nativeElement;',
    "element.insertAdjacentHTML('beforeend', document.referrer);",
    "this.renderer.setProperty(element, 'innerHTML', location.hash);",
  ].join('\n');
  // With Angular's types installed and without them: the annotation alone ties `host` to Angular.
  for (const files of [{ ...angularCore, ...dompurify }, dompurify]) {
    const findings = defaultFindingsOf('dom-xss-sink', angularView(body), files);
    assert.deepEqual(
      findings.map((finding) => finding.message.split(' unsanitized')[0]),
      [
        '`location.hash` reaches `innerHTML`',
        '`document.referrer` reaches `insertAdjacentHTML()`',
        "`location.hash` reaches `Renderer2.setProperty(..., 'innerHTML')`",
      ],
    );
  }
  const injected = angularView(
    'this.host.nativeElement.outerHTML = location.hash;',
    'private host = inject(ElementRef);',
  );
  assert.equal(defaultFindingsOf('dom-xss-sink', injected, { ...angularCore, ...dompurify }).length, 1);
});

test('dom-xss-sink: text writes, sanitized HTML and look-alike nativeElement receivers are clean', () => {
  const body = [
    'this.host.nativeElement.textContent = location.hash;',
    'this.host.nativeElement.innerHTML = DOMPurify.sanitize(location.hash);',
    "this.renderer.setProperty(this.host.nativeElement, 'textContent', location.hash);",
    'this.other.nativeElement.innerHTML = location.hash;',
  ].join('\n');
  const members =
    'constructor(private host: ElementRef, private renderer: Renderer2, private other: { nativeElement: any }) {}';
  assert.equal(findingsOf('dom-xss-sink', angularView(body, members), { ...angularCore, ...dompurify }).length, 0);
  const localClass =
    'class ElementRef { nativeElement: any }\ndeclare const ref: ElementRef;\nref.nativeElement.innerHTML = location.hash;';
  assert.equal(findingsOf('dom-xss-sink', localClass).length, 0);
});

test('dom-xss-sink: Lit unsafeHTML and unsafeSVG directives', () => {
  const sources = [
    "import { unsafeHTML } from 'lit/directives/unsafe-html.js';\nexport const view = unsafeHTML(location.hash);",
    "import { unsafeSVG as svg } from 'lit-html/directives/unsafe-svg.js';\nexport const view = svg(document.referrer);",
  ];
  for (const source of sources) assert.equal(defaultFindingsOf('dom-xss-sink', source).length, 1, source);
  const runtime =
    "import { unsafeHTML } from 'lit/directives/unsafe-html.js';\nexport const view = (content: string) => unsafeHTML(content);";
  const contextual = findingsOf('dom-xss-sink', runtime);
  assert.equal(contextual.length, 1);
  assert.ok(contextual[0].contextualReason);
});

test('dom-xss-sink: static and sanitized Lit directives and other unsafeHTML functions are clean', () => {
  const clean = [
    "import { unsafeHTML } from 'lit/directives/unsafe-html.js';\nexport const view = unsafeHTML('<b>Saved</b>');",
    "import { unsafeHTML } from 'lit/directives/unsafe-html.js';\nimport DOMPurify from 'dompurify';\nexport const view = unsafeHTML(DOMPurify.sanitize(location.hash));",
    'const unsafeHTML = (value: string) => value;\nexport const view = unsafeHTML(location.hash);',
  ];
  for (const source of clean) assert.equal(findingsOf('dom-xss-sink', source, dompurify).length, 0, source);
});

test('dom-xss-sink: the Solid innerHTML prop', () => {
  const source =
    "import { createSignal } from 'solid-js';\nexport const View = () => <div innerHTML={location.hash} />;";
  const findings = defaultFindingsOf('dom-xss-sink', source, jsxTypes, 'view.tsx');
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /Solid `innerHTML` prop/);
  // Only a comment before the first token is a pragma; this string does not change the runtime.
  const inertPragma =
    "import { createSignal } from 'solid-js';\nexport const note = '@jsxImportSource preact';\nexport const View = () => <div innerHTML={location.hash} />;";
  assert.equal(defaultFindingsOf('dom-xss-sink', inertPragma, jsxTypes, 'view.tsx').length, 1);
});

test('dom-xss-sink: sanitized Solid HTML and innerHTML outside Solid are clean', () => {
  const clean = [
    "import DOMPurify from 'dompurify';\nimport { createSignal } from 'solid-js';\nexport const View = () => <div innerHTML={DOMPurify.sanitize(location.hash)} />;",
    "/** @jsxImportSource preact */\nimport { createSignal } from 'solid-js';\nexport const View = () => <div innerHTML={location.hash} />;",
    "import { createSignal } from 'solid-js';\ndeclare const Card: (props: { innerHTML: string }) => any;\nexport const View = () => <Card innerHTML={location.hash} />;",
  ];
  for (const source of clean)
    assert.equal(findingsOf('dom-xss-sink', source, { ...jsxTypes, ...dompurify }, 'view.tsx').length, 0, source);
});

test('frontend-storage-secret-token: React Native AsyncStorage credentials', () => {
  const header =
    "import AsyncStorage from '@react-native-async-storage/async-storage';\ndeclare const token: string;\n";
  const findings = findingsOf('frontend-storage-secret-token', `${header}AsyncStorage.setItem('authToken', token);`);
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /AsyncStorage keeps it unencrypted/);
  const clean = [
    `${header}AsyncStorage.setItem('theme', token);`,
    "declare const token: string;\nconst AsyncStorage = { setItem(_key: string, _value: string) {} };\nAsyncStorage.setItem('authToken', token);",
  ];
  for (const source of clean) assert.equal(findingsOf('frontend-storage-secret-token', source).length, 0, source);
});

test('postmessage-missing-origin-check: window.onmessage handlers', () => {
  const sources = [
    'declare function render(value: unknown): void;\nwindow.onmessage = (event) => { render(event.data); };',
    'declare function render(value: unknown): void;\nwindow.onmessage = function (event) { render(event.data); };',
  ];
  for (const source of sources)
    assert.equal(defaultFindingsOf('postmessage-missing-origin-check', source).length, 1, source);
  const clean = [
    "declare function render(value: unknown): void;\nwindow.onmessage = (event) => { if (event.origin !== 'https://app.example') return; render(event.data); };",
    "declare function render(value: unknown): void;\nconst worker = new Worker('w.js');\nworker.onmessage = (event) => render(event.data);",
    'declare function render(value: unknown): void;\nconst channel = new MessageChannel();\nchannel.port1.onmessage = (event) => render(event.data);',
    'declare function render(value: unknown): void;\nself.onmessage = (event) => render(event.data);',
  ];
  for (const source of clean) assert.equal(findingsOf('postmessage-missing-origin-check', source).length, 0, source);
});

const hostListener = (decorator: string, method: string) =>
  `import { HostListener } from '@angular/core';\ndeclare function render(value: unknown): void;\nexport class Frame {\n${decorator}\n${method}\n}`;

test('postmessage-missing-origin-check: Angular @HostListener window:message methods', () => {
  const sources = [
    hostListener(
      "@HostListener('window:message', ['$event'])",
      'onMessage(event: MessageEvent) { render(event.data); }',
    ),
    hostListener(
      "@HostListener('window:message', ['$event.type', '$event'])",
      'onMessage(type: string, event: MessageEvent) { render(event.data); }',
    ),
    hostListener("@HostListener('window:message', ['$event.data'])", 'onMessage(data: unknown) { render(data); }'),
  ];
  for (const files of [angularCore, {}])
    for (const source of sources)
      assert.equal(defaultFindingsOf('postmessage-missing-origin-check', source, files).length, 1, source);
  const diagnostic = hostListener(
    "@HostListener('window:message', ['$event'])",
    'onMessage(event: MessageEvent) { console.log(event.data); }',
  );
  const findings = findingsOf('postmessage-missing-origin-check', diagnostic, angularCore);
  assert.equal(findings.length, 1);
  assert.match(findings[0].contextualReason ?? '', /diagnostic output/);
});

test('postmessage-missing-origin-check: Angular listeners that check the sender or other events are clean', () => {
  const clean = [
    hostListener(
      "@HostListener('window:message', ['$event'])",
      "onMessage(event: MessageEvent) { if (event.origin !== 'https://app.example') return; render(event.data); }",
    ),
    hostListener(
      "@HostListener('window:message', ['$event.data', '$event.origin'])",
      "onMessage(data: unknown, origin: string) { if (origin === 'https://app.example') render(data); }",
    ),
    hostListener(
      "@HostListener('window:message', ['$event', '$event.origin'])",
      "onMessage(event: MessageEvent, origin: string) { if (origin === 'https://app.example') render(event.data); }",
    ),
    hostListener("@HostListener('window:message', ['$event.data'])", 'onMessage(_data: unknown) { render(null); }'),
    hostListener("@HostListener('window:resize', ['$event'])", 'onResize(event: UIEvent) { render(event.detail); }'),
    `declare function HostListener(name: string, args?: string[]): MethodDecorator;\nexport class Frame {\n@HostListener('window:message', ['$event'])\nonMessage(event: MessageEvent) { console.info(event.data); }\n}`,
  ];
  for (const source of clean)
    assert.equal(findingsOf('postmessage-missing-origin-check', source, angularCore).length, 0, source);
});

// directus v-field-template.vue before cd96879: `vue` is not installed, so `ref` returns `any`.
test('dom-xss-sink: an uninstalled Vue template ref typed with a DOM element is an HTML holder', () => {
  const source = [
    "import { ref } from 'vue';",
    'const contentEl = ref<HTMLElement | null>(null);',
    'export function render(model: string) {',
    '  const html = model.split(/x/).map((part) => `<span>${part}</span>`).join("");',
    '  if (contentEl.value) contentEl.value.innerHTML = html;',
    '  contentEl.value!.innerHTML = location.hash;',
    '}',
  ].join('\n');
  const findings = findingsOf('dom-xss-sink', source);
  assert.deepEqual(
    findings.map((finding) => [finding.line, Boolean(finding.contextualReason)]),
    [
      [5, true],
      [6, false],
    ],
  );
});

test('dom-xss-sink: Vue refs that do not name a DOM element, or are not Vue refs, stay unreported', () => {
  const clean = [
    "import { ref } from 'vue';\nconst state = ref<{ innerHTML: string }>({ innerHTML: '' });\nstate.value.innerHTML = location.hash;",
    "import { ref } from 'vue';\nconst el = ref(null);\nel.value.innerHTML = location.hash;",
    "import { ref } from 'vue';\nlet el = ref<HTMLElement | null>(null);\nel = ref<HTMLElement | null>(null);\nel.value.innerHTML = location.hash;",
    "import { ref } from './local-ref';\nconst el = ref<HTMLElement | null>(null);\nel.value.innerHTML = location.hash;",
    "import { ref } from 'vue';\ninterface HTMLWidgetElement { innerHTML: string }\nconst el = ref<HTMLWidgetElement>();\nel.value.innerHTML = location.hash;",
  ];
  for (const source of clean) assert.equal(findingsOf('dom-xss-sink', source).length, 0, source);
});
