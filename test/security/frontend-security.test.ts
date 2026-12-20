import { test } from 'node:test';
import assert from 'node:assert/strict';
import ts from 'typescript';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as frontend from '../../lib/security/exposure/frontend-security.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';
import path from 'node:path';
import { main as securityMain } from '../../lib/security/cli.js';
import { tempProject } from '../shared/temp-project.js';

const probe = {
  checks: {
    BinaryExpression: [frontend.checkAssignment],
    CallExpression: [frontend.checkCall],
    JsxAttribute: [frontend.checkJsxAttribute],
    PropertyAssignment: [frontend.checkProperty],
  },
};
const analyzeFile = createAnalyzer([probe]);
const compilerOptions = { lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'], jsx: ts.JsxEmit.Preserve };

const stubs = {
  dompurify: {
    'node_modules/dompurify/index.d.ts':
      'declare const DOMPurify: { sanitize(html: string): string }; export default DOMPurify;',
  },
  escapeHtml: {
    'node_modules/escape-html/index.d.ts':
      'declare function escapeHtml(text: string): string; export default escapeHtml;',
  },
  i18next: {
    'node_modules/react-i18next/index.d.ts': 'export declare function useTranslation(): { t(key: string): string };',
  },
  react: {
    'node_modules/@types/react/index.d.ts':
      'declare global { namespace JSX { interface IntrinsicElements { [name: string]: any } } }\nexport {};',
  },
  angular: {
    'node_modules/@angular/platform-browser/index.d.ts': [
      'export declare class DomSanitizer {',
      '  bypassSecurityTrustHtml(value: string): unknown;',
      '  bypassSecurityTrustResourceUrl(value: string): unknown;',
      '  sanitize(context: number, value: string | null): string | null;',
      '}',
    ].join('\n'),
  },
  vue: {
    'node_modules/vue/index.d.ts':
      'export declare function h(tag: string, props?: object): unknown;\ndeclare const Vue: { extend(options: object): unknown }; export default Vue;',
  },
};

// Findings of one rule for `source`, saved as `fileName` (a .tsx file for JSX).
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
  findingsOf(...args).filter((finding: LocatedFinding) => !finding.contextualReason);

test('dom-xss-sink: URL, referrer, form and postMessage values written as HTML are reported by default', () => {
  const sources = [
    'declare const el: HTMLElement;\nel.innerHTML = location.hash;',
    "declare const el: HTMLElement;\nel.innerHTML = '<p>' + decodeURIComponent(window.location.search.slice(1)) + '</p>';",
    "declare const el: HTMLElement;\nconst params = new URLSearchParams(location.search);\nel.innerHTML = `<h1>${params.get('q')}</h1>`;",
    'declare const el: HTMLElement;\nel.insertAdjacentHTML("beforeend", document.referrer);',
    'document.write(document.cookie);',
    'declare const input: HTMLInputElement;\nconst box = document.body;\nbox.outerHTML = input.value;',
    'declare const el: HTMLElement;\nwindow.addEventListener("message", (event) => { if (event.origin === "https://a.example") el.innerHTML = event.data; });',
    'declare const range: Range;\nrange.createContextualFragment(location.hash);',
  ];
  for (const source of sources) assert.equal(defaultFindingsOf('dom-xss-sink', source).length, 1, source);
});

test('dom-xss-sink: incidental markup characters in replacements do not escape HTML', () => {
  const source = [
    'declare const el: HTMLElement;',
    "el.innerHTML = location.hash.replace('&debug=1', '');",
    "el.innerHTML = location.hash.replace(/(?<id>\\d+)/g, '');",
    "el.innerHTML = location.hash.replace(/&/g, '&amp;');",
    "el.innerHTML = location.hash.replace('<', '&lt;');",
    "el.innerHTML = location.hash.replace(/</g, '<');",
    "el.innerHTML = location.hash.replaceAll('&', '&amp;').replaceAll('<', '&lt;');",
  ].join('\n');
  assert.deepEqual(
    findingsOf('dom-xss-sink', source).map(({ line }) => line),
    [2, 3, 4, 5, 6],
  );
});

test('dom-xss-sink: the message names the untrusted source', () => {
  const [finding] = findingsOf('dom-xss-sink', 'declare const el: HTMLElement;\nel.innerHTML = location.hash;');
  assert.match(finding.message, /^`location\.hash` reaches `innerHTML` unsanitized/);
});

test('dom-xss-sink: fetched and unknown dynamic values are contextual', () => {
  const sources = [
    'declare const el: HTMLElement;\nexport function render(html: string) { el.innerHTML = html; }',
    'declare const el: HTMLElement;\nexport async function load(url: string) { const response = await fetch(url); el.innerHTML = await response.text(); }',
    'declare const el: HTMLElement;\nexport async function load(url: string) { const data = await (await fetch(url)).json(); el.innerHTML = data.html; }',
    'declare const el: HTMLElement;\nfunction sanitize(value: string) { return value; }\nel.innerHTML = sanitize(location.hash);',
  ];
  for (const source of sources) {
    const found = findingsOf('dom-xss-sink', source);
    assert.equal(found.length, 1, source);
    assert.ok(found[0].contextualReason, source);
  }
});

test('dom-xss-sink: constants, numbers, escaped and sanitized values are clean', () => {
  const header =
    "import DOMPurify from 'dompurify';\nimport escapeHtml from 'escape-html';\nimport { useTranslation } from 'react-i18next';\n";
  const bodies = [
    "el.innerHTML = '<b>static</b>';",
    'el.innerHTML = `<li>${items.length}</li>`;',
    'el.innerHTML = String(items.length) + count;',
    'el.innerHTML = DOMPurify.sanitize(location.hash);',
    'const clean = DOMPurify.sanitize(location.hash); el.innerHTML = `<p>${clean}</p>`;',
    'el.innerHTML = escapeHtml(location.hash);',
    "el.innerHTML = location.hash.replace(/</g, '&lt;');",
    "const { t } = useTranslation(); el.innerHTML = t('greeting');",
    "const mode: 'a' | 'b' = pick(); el.innerHTML = mode;",
    "el.insertAdjacentHTML('beforeend', DOMPurify.sanitize(location.hash));",
    "el.innerHTML = '';",
  ];
  const files = { ...stubs.dompurify, ...stubs.escapeHtml, ...stubs.i18next };
  for (const body of bodies) {
    const source = `${header}declare const el: HTMLElement; declare const items: string[]; declare const count: number; declare function pick(): 'a' | 'b';\n${body}`;
    assert.equal(findingsOf('dom-xss-sink', source, files).length, 0, body);
  }
});

test('dom-xss-sink: a translation call is clean unless it turns interpolation escaping off', () => {
  const files = {
    'node_modules/react-i18next/index.d.ts':
      'export declare function useTranslation(): { t(key: string, options?: object): string };',
  };
  const header =
    "import { useTranslation } from 'react-i18next';\ndeclare const el: HTMLElement;\nconst { t } = useTranslation();\n";
  const clean = [
    "el.innerHTML = t('k', { name: location.hash });",
    "el.innerHTML = t('k', { name: location.hash, interpolation: { escapeValue: true } });",
    "el.innerHTML = t('k', { interpolation: { escapeValue: false } });",
  ];
  for (const body of clean) assert.equal(findingsOf('dom-xss-sink', header + body, files).length, 0, body);
  const unescaped = "el.innerHTML = t('k', { name: location.hash, interpolation: { escapeValue: false } });";
  assert.equal(findingsOf('dom-xss-sink', header + unescaped, files).length, 1);
});

test('dom-xss-sink: a translation key and shorthand interpolation values are assessed', () => {
  const files = {
    'node_modules/react-i18next/index.d.ts':
      'export declare function useTranslation(): { t(key: string, options?: object): string };',
  };
  const header =
    "import { useTranslation } from 'react-i18next';\ndeclare const el: HTMLElement;\nconst { t } = useTranslation();\nconst name = location.hash;\n";
  const reported = [
    'el.innerHTML = t(location.hash);',
    "el.innerHTML = t('k', { name, interpolation: { escapeValue: false } });",
  ];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + body, files).length, 1, body);
  assert.equal(findingsOf('dom-xss-sink', header + "el.innerHTML = t('k', { name });", files).length, 0);
});

test('dom-xss-sink: Angular sanitize is safe only with a SecurityContext other than NONE', () => {
  const files = {
    'node_modules/@angular/platform-browser/index.d.ts':
      'export declare enum SecurityContext { NONE = 0, HTML = 1 }\nexport declare class DomSanitizer { sanitize(context: SecurityContext, value: string): string | null }',
  };
  const header =
    "import { DomSanitizer, SecurityContext } from '@angular/platform-browser';\ndeclare const el: HTMLElement;\nclass View { constructor(private sanitizer: DomSanitizer) {} render() {\n";
  const render = (body: string) => `${header}${body}\n} }`;
  assert.equal(
    findingsOf(
      'dom-xss-sink',
      render('el.innerHTML = this.sanitizer.sanitize(SecurityContext.HTML, location.hash)!;'),
      files,
    ).length,
    0,
  );
  assert.equal(
    findingsOf(
      'dom-xss-sink',
      render('el.innerHTML = this.sanitizer.sanitize(SecurityContext.NONE, location.hash)!;'),
      files,
    ).length,
    1,
  );
});

test('dom-xss-sink: a project type named MessageEvent is not a postMessage payload', () => {
  const source = `declare const element: HTMLElement;
    function render() {
      interface MessageEvent { data: string }
      const model: MessageEvent = { data: 'ready' };
      element.innerHTML = model.data;
    }`;
  assert.equal(defaultFindingsOf('dom-xss-sink', source).length, 0);
});

test('dom-xss-sink: a sanitizer called through a literal member name is clean, a computed one is not', () => {
  const header =
    "import DOMPurify from 'dompurify';\nimport _ from 'lodash';\ndeclare const el: HTMLElement; declare const method: 'sanitize';\n";
  const files = { ...stubs.dompurify, 'node_modules/lodash/index.d.ts': 'declare const _: any; export default _;' };
  const clean = [
    "el.innerHTML = DOMPurify['sanitize'](location.hash);",
    'el.innerHTML = DOMPurify[`sanitize`](location.hash);',
    "el['innerHTML'] = (DOMPurify['sanitize'] as (html: string) => string)(location.hash);",
    "el.innerHTML = _['escape'](location.hash);",
  ];
  for (const body of clean) assert.equal(findingsOf('dom-xss-sink', header + body, files).length, 0, body);
  const reported = ['el.innerHTML = DOMPurify[method](location.hash);', "el.innerHTML = _['trim'](location.hash);"];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + body, files).length, 1, body);
});

test('dom-xss-sink: only DOM receivers and the document are sinks', () => {
  const sources = [
    'const model = { innerHTML: "" };\nmodel.innerHTML = location.hash;',
    'declare const stream: WritableStreamDefaultWriter<string>;\nstream.write(location.hash);',
    'declare const anything: any;\nanything.innerHTML = location.hash;',
    'class Box { innerHTML = ""; insertAdjacentHTML(position: string, html: string) {} }\nnew Box().insertAdjacentHTML("x", location.hash);',
  ];
  for (const source of sources) assert.equal(findingsOf('dom-xss-sink', source).length, 0, source);
});

test('react-dangerously-set-inner-html: reports untrusted HTML, contextual for props', () => {
  const header = "import * as React from 'react';\n";
  const positive = `${header}export const View = () => <div dangerouslySetInnerHTML={{ __html: location.hash }} />;`;
  assert.equal(defaultFindingsOf('react-dangerously-set-inner-html', positive, stubs.react, 'view.tsx').length, 1);
  const shorthand = `${header}const __html = location.search;\nexport const View = () => <div dangerouslySetInnerHTML={{ __html }} />;`;
  assert.equal(defaultFindingsOf('react-dangerously-set-inner-html', shorthand, stubs.react, 'view.tsx').length, 1);
  const fromProps = `${header}export const View = (props: { html: string }) => <div dangerouslySetInnerHTML={{ __html: props.html }} />;`;
  const found = findingsOf('react-dangerously-set-inner-html', fromProps, stubs.react, 'view.tsx');
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('react-dangerously-set-inner-html: sanitized, static, escaped JSON-LD and non-React JSX are clean', () => {
  const header =
    "import * as React from 'react';\nimport DOMPurify from 'dompurify';\ndeclare const props: { html: string; data: object };\n";
  const files = { ...stubs.react, ...stubs.dompurify };
  const views = [
    '<div dangerouslySetInnerHTML={{ __html: DOMPurify.sanitize(props.html) }} />',
    "<div dangerouslySetInnerHTML={{ __html: '<b>x</b>' }} />",
    `<script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify(props.data).replace(/</g, '\\\\u003c') }} />`,
    `<script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify({ name: 'Sample' }) }} />`,
  ];
  for (const view of views)
    assert.equal(
      findingsOf('react-dangerously-set-inner-html', `${header}export const V = () => ${view};`, files, 'view.tsx')
        .length,
      0,
      view,
    );
  const notReact =
    'declare const props: { html: string };\nexport const V = () => <div dangerouslySetInnerHTML={{ __html: props.html }} />;';
  assert.equal(findingsOf('react-dangerously-set-inner-html', notReact, {}, 'view.tsx').length, 0);
});

test('react-dangerously-set-inner-html: JSON-LD data is reported, with the URL label kept through an object literal', () => {
  const header = "import * as React from 'react';\ndeclare const props: { data: object };\n";
  const jsonLd = (value: string) =>
    `${header}export const V = () => <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: ${value} }} />;`;
  const [fromUrl] = defaultFindingsOf(
    'react-dangerously-set-inner-html',
    `const name = location.hash.slice(1);\n${jsonLd('JSON.stringify({ name })')}`,
    stubs.react,
    'view.tsx',
  );
  assert.match(fromUrl?.message ?? '', /^`location\.hash`/);
  assert.match(fromUrl.message, /Escape `<`/);
  const [fromProps] = findingsOf(
    'react-dangerously-set-inner-html',
    jsonLd('JSON.stringify(props.data)'),
    stubs.react,
    'view.tsx',
  );
  assert.ok(fromProps?.contextualReason);
});

test('react-dangerously-set-inner-html: a destructured prop of an arrow component is a runtime value', () => {
  const header = "import * as React from 'react';\n";
  for (const view of [
    'export const View = ({ html }: { html: string }) => <div dangerouslySetInnerHTML={{ __html: html }} />;',
    'export const View = function ({ html }: { html: string }) { return <div dangerouslySetInnerHTML={{ __html: html }} />; };',
  ]) {
    const found = findingsOf('react-dangerously-set-inner-html', header + view, stubs.react, 'view.tsx');
    assert.equal(found.length, 1, view);
    assert.ok(found[0].contextualReason, view);
  }
});

test('react-dangerously-set-inner-html: a project wrapper that only returns sanitized or constant HTML is clean', () => {
  const sanitizer = [
    "import DOMPurify from 'dompurify';",
    "export function sanitizeHtml(html: string) { if (!html) return ''; return DOMPurify.sanitize(html); }",
    'export const cleanHtml = (html: string) => DOMPurify.sanitize(html);',
    'export function passThrough(html: string) { return html; }',
    'export function sometimesRaw(html: string, trusted: boolean) { if (trusted) return html; return DOMPurify.sanitize(html); }',
    'export function nestedReturn(html: string) { const clean = () => DOMPurify.sanitize(html); clean(); return html; }',
  ].join('\n');
  const files = { ...stubs.react, ...stubs.dompurify, 'sanitize.ts': sanitizer };
  const header =
    "import * as React from 'react';\nimport * as wrappers from './sanitize';\nimport { sanitizeHtml, cleanHtml, passThrough, sometimesRaw, nestedReturn } from './sanitize';\n";
  const view = (value: string) =>
    `${header}export const V = (props: { html: string }) => <div dangerouslySetInnerHTML={{ __html: ${value} }} />;`;
  const findings = (value: string) =>
    findingsOf('react-dangerously-set-inner-html', view(value), files, 'view.tsx').length;
  assert.equal(findings('sanitizeHtml(props.html)'), 0);
  assert.equal(findings('cleanHtml(props.html)'), 0);
  for (const unsafe of [
    'passThrough(props.html)',
    'sometimesRaw(props.html, false)',
    'nestedReturn(props.html)',
    'wrappers.sanitizeHtml(props.html) + props.html',
  ])
    assert.equal(findings(unsafe), 1, unsafe);
});

test('dom-xss-sink: a local sanitizing wrapper clears a URL value, a pass-through one does not', () => {
  const header = "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement;\n";
  const files = stubs.dompurify;
  const clean =
    'function clean(html: string) { return DOMPurify.sanitize(html); }\nel.innerHTML = clean(location.hash);';
  assert.equal(findingsOf('dom-xss-sink', header + clean, files).length, 0);
  const raw = 'function clean(html: string) { return html.trim(); }\nel.innerHTML = clean(location.hash);';
  assert.equal(findingsOf('dom-xss-sink', header + raw, files).length, 1);
});

test('dom-xss-sink: a wrapper is trusted only when every write to its returned variable is safe', () => {
  const header = "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement;\n";
  const wrapper = (body: string) => `function clean(input: string) { ${body} }\nel.innerHTML = clean(location.hash);`;
  const clean = [
    'let result = DOMPurify.sanitize(input); if (!result) result = ""; return result;',
    'let result = DOMPurify.sanitize(input); result = result.trim(); return result;',
    'const result = DOMPurify.sanitize(input); return result.trim();',
  ];
  for (const body of clean)
    assert.equal(findingsOf('dom-xss-sink', header + wrapper(body), stubs.dompurify).length, 0, body);
  const reported = [
    'let result = DOMPurify.sanitize(input); if (input.length > 3) result = input; return result;',
    'let result = DOMPurify.sanitize(input); if (input.length > 3) result = input; return result.trim();',
    'let result = DOMPurify.sanitize(input); const out = result; result = input; return out + result;',
    'let result = DOMPurify.sanitize(input); [result] = [input]; return result;',
  ];
  for (const body of reported)
    assert.equal(findingsOf('dom-xss-sink', header + wrapper(body), stubs.dompurify).length, 1, body);
});

test('dom-xss-sink: a string method on a sanitizer result is assessed by its own arguments', () => {
  const header = "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement;\n";
  const clean = [
    'el.innerHTML = DOMPurify.sanitize(location.hash).trim();',
    "el.innerHTML = DOMPurify.sanitize(location.hash).concat('<hr>');",
    "el.innerHTML = DOMPurify.sanitize(location.hash).replace(/</g, '&lt;');",
    'function clean(input: string) { return DOMPurify.sanitize(input).trim(); }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of clean) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 0, body);
  const reported = [
    'el.innerHTML = DOMPurify.sanitize(location.hash).concat(location.hash);',
    "el.innerHTML = DOMPurify.sanitize(location.hash).replace('x', location.hash);",
    'function clean(input: string) { return DOMPurify.sanitize(input).concat(input); }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 1, body);
});

test('dom-xss-sink: a string method on a variable holding a sanitizer result is assessed by its arguments', () => {
  const header = "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement;\n";
  const clean = [
    'const cleaned = DOMPurify.sanitize(location.hash);\nel.innerHTML = cleaned.trim();',
    'function clean(input: string) { const cleaned = DOMPurify.sanitize(input); return cleaned.concat("<hr>"); }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of clean) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 0, body);
  const reported = [
    'const cleaned = DOMPurify.sanitize(location.hash);\nel.innerHTML = cleaned.concat(location.hash);',
    'function clean(input: string) { let cleaned = DOMPurify.sanitize(input); return cleaned.concat(input); }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 1, body);
});

test('dom-xss-sink: a project method named like a string method is not a pass-through', () => {
  const header = 'declare const el: HTMLElement;\n';
  const own =
    'class Fragment { toString() { return location.hash; } concat(other: string) { return location.hash + other; } }\n';
  const reported = ['el.innerHTML = new Fragment().toString();', "el.innerHTML = new Fragment().concat('<hr>');"];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + own + body).length, 1, body);
  assert.equal(findingsOf('dom-xss-sink', header + 'el.innerHTML = String(5).toString();').length, 0);
});

test('dom-xss-sink: a member of a const object literal is trusted only while the object is only read', () => {
  const header = "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement;\n";
  const clean = [
    'const out = { html: DOMPurify.sanitize(location.hash) };\nel.innerHTML = out.html;',
    'function clean(input: string) { const out = { html: DOMPurify.sanitize(input) }; return out.html; }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of clean) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 0, body);
  const reported = [
    'const out = { html: DOMPurify.sanitize(location.hash) };\nout.html = location.hash;\nel.innerHTML = out.html;',
    'function clean(input: string) { const out = { html: DOMPurify.sanitize(input) }; out.html = input; return out.html; }\nel.innerHTML = clean(location.hash);',
    'declare function fill(target: { html: string }): void;\nfunction clean(input: string) { const out = { html: DOMPurify.sanitize(input) }; fill(out); return out.html; }\nel.innerHTML = clean(location.hash);',
  ];
  for (const body of reported) assert.equal(findingsOf('dom-xss-sink', header + body, stubs.dompurify).length, 1, body);
});

test('react-dangerously-set-inner-html: untyped automatic-runtime JSX counts as React when the project depends on it', async (context) => {
  const view =
    'export const View = ({ html }: { html: string }) => <div dangerouslySetInnerHTML={{ __html: html }} />;\n';
  const tsconfig = JSON.stringify({ compilerOptions: { jsx: 'react-jsx', strict: false, noEmit: true } });
  const output = context.mock.method(console, 'log', () => {});
  const scan = async (manifest: object) => {
    const project = tempProject(
      context,
      { 'package.json': JSON.stringify(manifest), 'tsconfig.json': tsconfig, 'view.tsx': view },
      { prefix: 'loadwise-app-' },
    );
    await securityMain(['--json', '--include-contextual', path.join(project, 'view.tsx')]);
    const { findings } = JSON.parse(String(output.mock.calls.at(-1)?.arguments[0]));
    return findings.filter((finding: LocatedFinding) => finding.ruleId === 'react-dangerously-set-inner-html').length;
  };
  assert.equal(await scan({ private: true, dependencies: { react: '^18.3.0' } }), 1);
  assert.equal(await scan({ private: true, dependencies: { 'solid-js': '^1.8.0' } }), 0);
});

const angularClass = (body: string) =>
  `import { DomSanitizer } from '@angular/platform-browser';\nimport DOMPurify from 'dompurify';\nexport class Preview {\n  constructor(private sanitizer: DomSanitizer) {}\n  show(html: string) { ${body} }\n}`;

test('angular-bypass-security-trust: DomSanitizer bypass of dynamic values', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const untrusted = findingsOf(
    'angular-bypass-security-trust',
    angularClass('return this.sanitizer.bypassSecurityTrustHtml(location.hash);'),
    files,
  );
  assert.equal(untrusted.length, 1);
  assert.equal(untrusted[0].contextualReason, undefined);
  const dynamic = findingsOf(
    'angular-bypass-security-trust',
    angularClass('return this.sanitizer.bypassSecurityTrustHtml(html);'),
    files,
  );
  assert.equal(dynamic.length, 1);
  assert.ok(dynamic[0].contextualReason);
  const withoutTypes = findingsOf(
    'angular-bypass-security-trust',
    angularClass('return this.sanitizer.bypassSecurityTrustResourceUrl(html);'),
  );
  assert.equal(withoutTypes.length, 1);
});

test('angular-bypass-security-trust: literals, sanitized values and other classes are clean', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const clean = [
    "return this.sanitizer.bypassSecurityTrustHtml('<b>x</b>');",
    'return this.sanitizer.bypassSecurityTrustHtml(DOMPurify.sanitize(html));',
  ];
  for (const body of clean)
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, 0, body);
  const other =
    'class Trust { bypassSecurityTrustHtml(value: string) { return value; } }\nexport const trusted = new Trust().bypassSecurityTrustHtml(location.hash);';
  assert.equal(findingsOf('angular-bypass-security-trust', other).length, 0);
});

test('angular-bypass-security-trust: bracket calls with a literal method name only', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const cases: [string, number][] = [
    ["return this.sanitizer['bypassSecurityTrustHtml'](html);", 1],
    ['return this.sanitizer[`bypassSecurityTrustResourceUrl`](html);', 1],
    ["return (this.sanitizer!['bypassSecurityTrustHtml' as const])(html);", 1],
    ["return this.sanitizer['bypassSecurityTrustHtml']('<b>x</b>');", 0],
    ["return this.sanitizer['bypassSecurityTrustHtml'](DOMPurify.sanitize(html));", 0],
    ["const method = 'bypassSecurityTrustHtml' as const; return this.sanitizer[method](html);", 0],
  ];
  for (const [body, count] of cases)
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, count, body);
});

test('angular-bypass-security-trust: the first value of a literal tuple spread is assessed', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const cases: [string, number][] = [
    ["return this.sanitizer['bypassSecurityTrustHtml'](...([DOMPurify.sanitize(html)] as const));", 0],
    ["return this.sanitizer['bypassSecurityTrustHtml'](...([html] as const));", 1],
  ];
  for (const [body, count] of cases)
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, count, body);
});

test('angular-bypass-security-trust: literal spreads resolve to the first supplied value', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const cases: [string, number][] = [
    ["...[], '<b>x</b>'", 0],
    ['...[], html', 1],
    ["...(await ([] as const)), ...[...[]], '<b>x</b>'", 0],
    ['...([] as const), ...[...[]], html', 1],
    ["...[...[], '<b>x</b>']", 0],
    ['...[...[]], ...[...[html]]', 1],
    ['', 0],
    ['...[], ...([] as const)', 0],
    ['...[, html]', 0],
    ['...[...[,]], html', 0],
    ["...html, '<b>x</b>'", 1],
    ["...[...html], '<b>x</b>'", 1],
    ["...'a', html", 0],
    ["...'', html", 1],
    ["...(await ('a' as const)), html", 0],
    ['...[...``], ...`a`, html', 0],
    ['...[...``], html', 1],
    ["...''", 0],
  ];
  for (const [passed, count] of cases) {
    // The async arrow makes `await` parse as an await expression.
    const body = `return async () => this.sanitizer['bypassSecurityTrustHtml'](${passed});`;
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, count, body);
  }
});

test('angular-bypass-security-trust: a spread that may pass nothing is contextual', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const bodyOfCall = (type: string, passed: string) =>
    `declare const tags: ${type}; return this.sanitizer.bypassSecurityTrustHtml(${passed});`;
  const contextual: [string, string][] = [
    ["'a'[]", '...tags, html'],
    ["'a'[]", '...[...tags, html]'],
    ["'a'[]", '...[], ...tags, html'],
    ['number[]', '...tags, html'],
    ["['a'?]", '...tags, html'],
  ];
  for (const [type, passed] of contextual) {
    const body = bodyOfCall(type, passed);
    const found = findingsOf('angular-bypass-security-trust', angularClass(body), files);
    assert.equal(found.length, 1, body);
    assert.ok(found[0].contextualReason, body);
  }
  for (const type of ["['a']", "readonly ['a', 'b']"]) {
    const body = bodyOfCall(type, '...tags, html');
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, 0, body);
  }
});

test('angular-bypass-security-trust: every value that may be passed first is assessed', () => {
  const files = { ...stubs.angular, ...stubs.dompurify };
  const bodyOfCall = (passed: string) =>
    `declare const tags: 'a'[]; declare const more: number[]; return this.sanitizer.bypassSecurityTrustHtml(${passed});`;
  const safe = [
    '...tags',
    "...tags, '<b>x</b>'",
    "...tags, ...more, '<b>x</b>'",
    "...[...tags, ...[...more]], '<b>x</b>'",
    '...tags, ...[,], html',
  ];
  for (const passed of safe) {
    const body = bodyOfCall(passed);
    assert.equal(findingsOf('angular-bypass-security-trust', angularClass(body), files).length, 0, body);
  }
  const mixed = ['...tags, ...more, html', '...[...tags, ...[...more]], location.hash', "...tags, ...html, '<b>x</b>'"];
  for (const passed of mixed) {
    const body = bodyOfCall(passed);
    const found = findingsOf('angular-bypass-security-trust', angularClass(body), files);
    assert.equal(found.length, 1, body);
    assert.ok(found[0].contextualReason, body);
  }
});

test('vue-v-html-unsanitized: innerHTML in a render function from vue', () => {
  const rendered = "import { h } from 'vue';\nexport const view = () => h('div', { innerHTML: location.hash });";
  assert.equal(defaultFindingsOf('vue-v-html-unsanitized', rendered, stubs.vue).length, 1);
  const vueTwo =
    "import Vue from 'vue';\nexport default Vue.extend({ render(h: any) { return h('div', { domProps: { innerHTML: (this as any).html } }); } });";
  const found = findingsOf('vue-v-html-unsanitized', vueTwo, stubs.vue);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('vue-v-html-unsanitized: other h functions, static and sanitized values are clean', () => {
  const clean = [
    "declare function h(tag: string, props: object): unknown;\nh('div', { innerHTML: location.hash });",
    "import { h } from 'vue';\nh('div', { innerHTML: '<b>x</b>' });",
    "import { h } from 'vue';\nimport DOMPurify from 'dompurify';\nh('div', { innerHTML: DOMPurify.sanitize(location.hash) });",
    'export const options = { domProps: { innerHTML: location.hash } };',
  ];
  for (const source of clean)
    assert.equal(findingsOf('vue-v-html-unsanitized', source, { ...stubs.vue, ...stubs.dompurify }).length, 0, source);
});

test('frontend-storage-secret-token: credentials stored under a sensitive key in web storage', () => {
  const sources = [
    "declare const value: string;\nlocalStorage.setItem('token', value);",
    "declare const value: string;\nlocalStorage.setItem('authToken', value);",
    "declare const value: string;\nsessionStorage.setItem('jwt', value);",
    "declare const value: string;\nwindow.localStorage.setItem('refresh_token', value);",
    "declare const value: string;\nconst KEY = 'accessToken';\nlocalStorage.setItem(KEY, value);",
    'declare const value: string; declare const user: string;\nlocalStorage.setItem(`apiKey:${user}`, value);',
  ];
  for (const source of sources) {
    const lastLine = source.split('\n').length;
    assert.deepEqual(
      findingsOf('frontend-storage-secret-token', source).map((finding) => finding.line),
      [lastLine],
      source,
    );
  }
});

test('frontend-storage-secret-token: matches the key, not the value, and only on Storage', () => {
  const clean = [
    "localStorage.setItem('theme', 'token-dark');",
    "declare const user: { token: string };\nlocalStorage.setItem('profile', JSON.stringify(user));",
    "declare const value: string;\nlocalStorage.setItem('csrfToken', value);",
    "declare const value: string;\nlocalStorage.setItem('page_token', value);",
    "declare const cache: Map<string, string> & { setItem(key: string, value: string): void };\ncache.setItem('token', 'x');",
    "declare const anything: any;\nanything.setItem('token', 'x');",
    'declare const key: string;\nlocalStorage.setItem(key, "x");',
    "localStorage.setItem('access_token', '');\nsessionStorage.removeItem('access_token');",
    "const EMPTY = '';\nlocalStorage.setItem('access_token', EMPTY);",
  ];
  for (const source of clean) assert.equal(findingsOf('frontend-storage-secret-token', source).length, 0, source);
});

test('frontend-storage-secret-token: awaited and mutable-property values are still reported', () => {
  const sources = [
    "declare const pending: Promise<''>;\nasync function save() { localStorage.setItem('access_token', await pending); }",
    "const state = { value: '' };\nfunction load(token: string) { state.value = token; }\nload('x');\nif (state.value === '') localStorage.setItem('access_token', state.value);",
  ];
  for (const source of sources) assert.equal(findingsOf('frontend-storage-secret-token', source).length, 1, source);
});

test('postmessage-missing-origin-check: wildcard target origin', () => {
  const sensitive = "declare const secret: string;\nwindow.parent.postMessage({ token: secret }, '*');";
  assert.equal(defaultFindingsOf('postmessage-missing-origin-check', sensitive).length, 1);
  const plain = findingsOf('postmessage-missing-origin-check', "window.parent.postMessage('ready', '*');");
  assert.equal(plain.length, 1);
  assert.match(plain[0].contextualReason ?? '', /public data/);
  const options = findingsOf('postmessage-missing-origin-check', "window.postMessage('x', { targetOrigin: '*' });");
  assert.equal(options.length, 1);
});

test('wildcard postMessage follows sensitive fields inside nested literal data', () => {
  const defaults = (payload: string) =>
    defaultFindingsOf('postmessage-missing-origin-check', `window.parent.postMessage(${payload}, '*');`).length;
  assert.equal(defaults('{ action: "done", data: { token: data.token } }'), 1);
  assert.equal(defaults('{ results: [{ token }] }'), 1);
  assert.equal(defaults('{ get token() { return secret; } }'), 1);
  assert.equal(defaults('{ data: { token }, ...{ data: { ready: true } } }'), 0);
  assert.equal(defaults('{ data: { ready: true }, debug() { return { token }; } }'), 0);
});

test('postmessage-missing-origin-check: a named origin, workers and ports are clean', () => {
  const clean = [
    "window.parent.postMessage('ready', 'https://app.example');",
    "window.parent.postMessage('ready', location.origin);",
    "const worker = new Worker('w.js');\nworker.postMessage({ token: 'x' });",
    "const channel = new MessageChannel();\nchannel.port1.postMessage({ token: 'x' });",
  ];
  for (const source of clean) assert.equal(findingsOf('postmessage-missing-origin-check', source).length, 0, source);
});

const registrationLine = (source: string) =>
  source.split('\n').findIndex((line) => line.includes("addEventListener('message'")) + 1;

test('postmessage-missing-origin-check: diagnostic-only listeners remain contextual', () => {
  const sources = [
    "window.addEventListener('message', (event) => { console.log(event.data); });",
    "const onMessage = (event: MessageEvent) => { console.log(event.data.type); };\nwindow.addEventListener('message', onMessage);",
    "const onMessage = ({ data }: MessageEvent) => { console.log(data); };\nwindow.addEventListener('message', onMessage);",
    "window.addEventListener('message', (event) => { const { data } = event; console.log(data); });",
  ];
  for (const source of sources) {
    const findings = findingsOf('postmessage-missing-origin-check', source);
    assert.equal(findings.length, 1, source);
    assert.match(findings[0].contextualReason ?? '', /diagnostic output/, source);
    assert.equal(findings[0].line, registrationLine(source), source);
  }
});

test('postmessage-missing-origin-check: bounded iframe dimensions are bounded layout, other dimensions widget layout', () => {
  const rule = 'postmessage-missing-origin-check';
  const layout = [
    'declare const frame: HTMLIFrameElement;',
    "window.addEventListener('message', (event) => {",
    '  const size = `${Math.min(1024, Math.max(0, Number(event.data.height)))}px`;',
    "  if (event.data.kind === 'resize') frame.style.height = size;",
    '});',
  ].join('\n');
  const [finding] = findingsOf(rule, layout);
  assert.match(finding?.contextualReason ?? '', /bounded layout/);
  assert.equal(finding.line, registrationLine(layout));

  const widgetLayout = [
    layout.replace('1024', '1000000'),
    layout.replace('HTMLIFrameElement', '{ style: CSSStyleDeclaration }'),
    layout.replace('frame.style.height = size;', 'frame.style.height = event.data.height;'),
  ];
  for (const source of widgetLayout) {
    const [widget, ...rest] = findingsOf(rule, source);
    assert.equal(rest.length, 0, source);
    assert.match(widget?.contextualReason ?? '', /widget layout/, source);
  }

  const controls = [
    layout.replace('const size', 'let size'),
    layout.replace('frame.style.height = size;', '{ frame.style.height = size; recordOperation(event.data); }'),
    layout.replace('event.data.kind', 'recordOperation(event.data)'),
  ];
  for (const source of controls) {
    const findings = defaultFindingsOf(rule, source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].line, registrationLine(source), source);
  }
});

test('postmessage-missing-origin-check: unknown operations remain in the default report', () => {
  const rule = 'postmessage-missing-origin-check';
  const listener = "window.addEventListener('message', (event) => { recordOperation(event.data); });";
  const diagnosticCall = listener.replace('recordOperation(event.data)', 'console.log(recordOperation(event.data))');
  const customLogger = [
    'function setup(console: { log(value: unknown): void }) {',
    listener.replace('recordOperation', 'console.log'),
    '}',
  ].join('\n');
  const guarded = listener.replace(
    '{ recordOperation',
    '{ if (event.origin !== window.location.origin) return; recordOperation',
  );
  const mutableHandler = [
    'let onMessage = (event: MessageEvent) => console.log(event.data);',
    'onMessage = (event) => recordOperation(event.data);',
    "window.addEventListener('message', onMessage);",
  ].join('\n');
  const sensitiveEffect = listener.replace(
    'recordOperation(event.data)',
    "localStorage.setItem('token', event.data.token)",
  );
  for (const source of [listener, diagnosticCall, customLogger, mutableHandler, sensitiveEffect]) {
    const findings = defaultFindingsOf(rule, source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].line, registrationLine(source), source);
  }
  assert.deepEqual(findingsOf(rule, guarded), []);
});

test('postmessage-missing-origin-check: growing log state and layout with another effect stay default', () => {
  const rule = 'postmessage-missing-origin-check';
  const sources = [
    [
      'declare function updateLog(update: (previous: string[]) => string[]): void;',
      "window.addEventListener('message', (event) => {",
      '  updateLog((previous) => [...previous, String(event.data.summary)]);',
      '});',
    ].join('\n'),
    [
      'declare const frame: HTMLIFrameElement;',
      'declare function notifyReady(): void;',
      "window.addEventListener('message', (event) => {",
      '  frame.style.height = `${Math.min(512, Math.max(0, Number(event.data.height)))}px`;',
      '  if (event.data.ready === true) notifyReady();',
      '});',
    ].join('\n'),
  ];
  for (const source of sources) {
    const findings = defaultFindingsOf(rule, source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].line, registrationLine(source), source);
    const guarded = source.replace('(event) => {', '(event) => {\n  if (event.origin !== location.origin) return;');
    assert.deepEqual(findingsOf(rule, guarded), []);
  }
});

test('postmessage-missing-origin-check: widget resize, loading and scroll listeners are contextual', () => {
  const rule = 'postmessage-missing-origin-check';
  const widget = [
    'declare const iframe: HTMLIFrameElement;',
    'declare function setIframeHeight(value: string): void;',
    'declare function setIsLoading(value: boolean): void;',
    "window.addEventListener('message', (event) => {",
    "  if (event.data.type === 'resize') {",
    '    const newHeight = `${event.data.bodyHeight + 24}px`;',
    '    setIframeHeight(newHeight);',
    '    iframe.style.height = newHeight;',
    '    if (event.data.isLoaded) setIsLoading(false);',
    '  }',
    "  if (event.data.type === 'close') document.body.scrollIntoView();",
    '});',
  ].join('\n');
  const [finding, ...rest] = findingsOf(rule, widget);
  assert.equal(rest.length, 0);
  assert.match(finding?.contextualReason ?? '', /widget layout/);
  assert.equal(finding.line, registrationLine(widget));

  const privileged = [
    widget.replace('setIsLoading(false);', 'setInputValue(event.data.value);'),
    widget.replace('setIsLoading(false);', 'setMessages((previous) => [...previous, JSON.stringify(event.data)]);'),
    widget.replace('setIsLoading(false);', 'location.href = event.data.url;'),
    widget.replace('setIsLoading(false);', 'document.body.innerHTML = event.data.html;'),
    widget.replace('setIsLoading(false);', 'sdk.login(event.data.token);'),
  ].map((source) =>
    source.replace(
      'declare function setIsLoading',
      'declare function setInputValue(value: unknown): void;\ndeclare function setMessages(update: (previous: string[]) => string[]): void;\ndeclare const sdk: { login(token: string): void };\ndeclare function setIsLoading',
    ),
  );
  for (const source of privileged) {
    const findings = defaultFindingsOf(rule, source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].line, registrationLine(source), source);
  }
});

test('postmessage-missing-origin-check: route loaders do not prove exclusive component use', () => {
  const rule = 'postmessage-missing-origin-check';
  const fileName = 'app/routes/dev-tools.tsx';
  const listener = [
    'export default function DiagnosticPage() {',
    '  const [messages, updateLog] = useState<string[]>([]);',
    '  useEffect(() => {',
    "    window.addEventListener('message', (event) => {",
    '      updateLog((previous) => [...previous, String(event.data.summary)]);',
    '    });',
    '  }, []);',
    '  return <div>{messages.join(" ")}</div>;',
    '}',
  ].join('\n');
  const loader = [
    'export const loader = () => {',
    "  if (process.env.NODE_ENV !== 'development') { throw new Error('Development only'); }",
    '};',
  ].join('\n');
  const routes = [
    "import { remixRoutesOptionAdapter } from '@react-router/remix-routes-option-adapter';",
    "import { flatRoutes } from 'remix-flat-routes';",
    'export default remixRoutesOptionAdapter((defineRoutes) => {',
    "  return flatRoutes('routes', defineRoutes, { ignoredRouteFiles: ['**/.*'] });",
    '});',
  ].join('\n');
  const files = {
    'react-router.config.ts': "export default { appDirectory: 'app', ssr: true };",
    'app/routes.ts': routes,
  };
  const component = "import { useEffect, useState } from 'react';\n" + listener;
  const assess = (gate: string, config: Record<string, string> = files, body = component) =>
    findingsOf(rule, gate + '\n' + body, config, fileName);
  const alwaysDefault = [
    assess(loader),
    assess(''),
    assess(loader.replace('throw new Error', 'return new Error')),
    assess('const process = { env: { NODE_ENV: "development" } };\n' + loader),
    assess(loader + '\nexport const clientLoader = () => null;'),
    assess(loader, { ...files, 'app/routes.ts': routes.replace("'routes',", "'pages',") }),
    assess(loader, {
      ...files,
      'react-router.config.ts': files['react-router.config.ts'].replace('ssr: true', 'ssr: false'),
    }),
    assess(loader, files, component.replace('export default function', 'export function')),
    assess(loader, {
      ...files,
      'app/preview.tsx': "import Page from './routes/dev-tools.js'; export const Preview = Page;",
    }),
    ...[
      "export const Preview = () => import('./routes/dev-tools.js');",
      "export const Preview = () => import /* preview */ ('./routes/dev-tools.js');",
      "import Preview = require('./routes/dev-tools.js'); export { Preview };",
      "export const previews = import.meta.glob('./routes/*.tsx');",
    ].map((preview) => assess(loader, { ...files, 'app/preview.tsx': preview })),
    assess(loader, files, component + '\nexport const Preview = DiagnosticPage;'),
  ];
  for (const control of alwaysDefault) {
    assert.equal(control.length, 1);
    assert.equal(control[0].contextualReason, undefined);
  }
});

test('postmessage-missing-origin-check: listeners that check origin or source, or are not window listeners, are clean', () => {
  const clean = [
    "window.addEventListener('message', (event) => { if (event.origin !== 'https://a.example') return; console.log(event.data); });",
    "declare const frame: Window;\nwindow.addEventListener('message', (event) => { if (event.source !== frame) return; console.log(event.data); });",
    "window.addEventListener('message', ({ data, origin }) => { console.log(origin, data); });",
    "declare function isTrusted(event: MessageEvent): boolean;\nwindow.addEventListener('message', (event) => { if (isTrusted(event)) console.log(event.data); });",
    "window.addEventListener('message', (event) => { console.log(event.ports); });",
    "const channel = new MessageChannel();\nchannel.port1.addEventListener('message', (event) => { console.log(event.data); });",
    "const worker = new Worker('w.js');\nworker.addEventListener('message', (event) => { console.log(event.data); });",
    "window.addEventListener('click', (event) => { console.log(event.detail); });",
    "self.addEventListener('message', (event) => { console.log(event.data); });",
    "addEventListener('message', (event) => { console.log(event.data); });",
  ];
  for (const source of clean) assert.equal(findingsOf('postmessage-missing-origin-check', source).length, 0, source);
});

test('DOM HTML sinks resolve static bracket members to their DOM declarations', () => {
  const findings = defaultFindingsOf(
    'dom-xss-sink',
    `
    declare const element: HTMLElement;
    declare const member: 'innerHTML';
    const model = { innerHTML: '', insertAdjacentHTML(_position: string, _html: string) {} };
    element['innerHTML'] = location.hash;
    element['insertAdjacentHTML' as const]('beforeend', document.referrer);
    element[member] = location.hash;
    model['innerHTML'] = location.hash;
    model['insertAdjacentHTML']('beforeend', location.hash);
  `,
  );
  assert.equal(findings.length, 2);
  assert.match(findings[0].message, /innerHTML/);
  assert.match(findings[1].message, /insertAdjacentHTML/);
});

test('DOM HTML findings trace static browser source members and built-in calls', () => {
  const findings = defaultFindingsOf(
    'dom-xss-sink',
    `
    declare const element: HTMLElement;
    declare const input: HTMLInputElement;
    declare const message: MessageEvent<string>;
    element.innerHTML = window['location']['search'][('trim')]();
    element.outerHTML = input['value'];
    element.outerHTML = message['data'];
    element.innerHTML = window['location.hash'];
    function render(window: { location: { search: string } }) {
      element.innerHTML = window['location']['search'];
    }
  `,
  );
  assert.equal(findings.length, 3);
  assert.match(findings[0].message, /window\.location\.search/);
  assert.match(findings[1].message, /form field/);
  assert.match(findings[2].message, /postMessage/);
});

test('DOM HTML source reads recognize optional DOM receivers and require a browser message member', () => {
  const findings = defaultFindingsOf(
    'dom-xss-sink',
    `
    declare const element: HTMLElement;
    declare const input: HTMLInputElement | undefined;
    declare const message: MessageEvent<string> | undefined;
    element.innerHTML = input?.['value'] ?? '';
    element.outerHTML = message?.['data'] ?? '';
    function render() {
      interface MessageEvent { data: string }
      const model: MessageEvent = { data: 'ready' };
      element.innerHTML = model['data'];
    }
  `,
  );
  assert.deepEqual(
    findings.map((finding) => finding.message.split(' reaches ')[0]),
    ['A form field value', 'The `postMessage` payload'],
  );
});
test('DOM sinks follow the selected field and only the last value of each literal property', () => {
  const source = [
    'declare const el: HTMLElement;',
    "const model = { html: 'safe', fragment: location.hash };",
    'el.innerHTML = model.html;',
    "el.innerHTML = JSON.stringify({ html: location.hash, ...{ html: 'safe' } });",
    'el.innerHTML = model.fragment;',
    "el.innerHTML = JSON.stringify({ html: 'safe', ...{ html: location.hash } });",
  ].join('\n');
  assert.deepEqual(
    findingsOf('dom-xss-sink', source)
      .filter((finding) => !finding.contextualReason)
      .map((finding) => finding.line),
    [5, 6],
  );
});

test('dom-xss-sink: a later write to a let variable replaces its clean initializer', () => {
  const source =
    "declare const el: HTMLElement;\nexport function render() { let html = ''; html = location.hash; el.innerHTML = html; }";
  assert.equal(defaultFindingsOf('dom-xss-sink', source).length, 1);
  const clean =
    "declare const el: HTMLElement;\nexport function render() { let html = ''; html = 'ok'; el.innerHTML = html; }";
  assert.equal(findingsOf('dom-xss-sink', clean).length, 0);
});

test('dom-xss-sink: a regex pattern argument is not inserted into the output', () => {
  const source =
    "import DOMPurify from 'dompurify';\ndeclare const el: HTMLElement; declare const html: string;\nel.innerHTML = DOMPurify.sanitize(html).replace(/ /g, '&nbsp;');";
  assert.equal(findingsOf('dom-xss-sink', source, stubs.dompurify).length, 0);
});

test('dom-xss-sink: a project-defined replace is not trusted as an escape', () => {
  const source =
    "declare const el: HTMLElement;\nconst util = { replace(value: string, pattern: RegExp, text: string) { return value; } };\nel.innerHTML = util.replace(location.hash, /</g, '&lt;');";
  const found = findingsOf('dom-xss-sink', source);
  assert.equal(found.length, 1);
});
