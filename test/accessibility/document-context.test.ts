import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import { checkTemplateFile } from './check-template-file.js';
import { withProgram } from '../performance/helpers.js';

test('HTML language notes recognize test and fixture paths independently of a tooling-like folder', () => {
  const page = '<html><head><title>Sample</title></head><body>Text</body></html>';
  for (const [name, contextual] of [
    ['test/utils/fixtures/admin-build/index.html', true],
    ['nodes/SpreadsheetFile/test/spreadsheet.html', true],
    ['tests/browser/site.html', true],
    ['src/fixtures/page.html', true],
    ['tools/site/index.html', false],
    ['public/spreadsheet.html', false],
  ] as const) {
    const [finding] = checkTemplateFile(name, page);
    assert.equal(finding.ruleId, 'a11y-html-missing-lang');
    assert.deepEqual([finding.line, finding.column], [1, 1]);
    assert.equal(!!finding.contextualReason, contextual, name);
  }
});

test('frame head use is contextual and a separate viewport in the application document stays actionable', () => {
  const source = [
    "import Frame, {PageLayout} from './iframe';",
    'const embedded = <meta name="viewport" content="maximum-scale=1" />;',
    'export const widget = <Frame head={embedded} />;',
    'const shared = <meta name="viewport" content="maximum-scale=1" />;',
    'export const sharedWidget = <Frame head={shared} />;',
    'export const normalHead = <head>{shared}</head>;',
    'export const page = <html lang="en"><head><meta name="viewport" content="maximum-scale=1" /></head></html>;',
    'export const layout = <PageLayout head={<meta name="viewport" content="maximum-scale=1" />} />;',
  ].join('\n');
  withProgram(
    '',
    {
      'Page.tsx': source,
      'iframe.tsx':
        "import {createPortal} from 'react-dom'; export function PageLayout({head}:any){return <head>{head}</head>} export default function Frame({head}:any){return <iframe>{createPortal(head, ref.contentDocument.head)}</iframe>}",
    },
    (program) => {
      const file = program.getSourceFiles?.().find((entry) => path.basename(entry.fileName) === 'Page.tsx');
      assert.ok(file);
      const findings = analyzeFile(program, file).filter(({ ruleId }) => ruleId === 'a11y-viewport-zoom-disabled');
      assert.deepEqual(
        findings.map(({ line, contextualReason }) => [line, !!contextualReason]),
        [
          [2, true],
          [4, false],
          [7, false],
          [8, false],
        ],
      );
      assert.match(findings[0].message, /maximum-scale=1.*embedded document/);
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});

test('frame context follows the rendered component, destination document and returned head', () => {
  const viewport = '<meta name="viewport" content="maximum-scale=1" />';
  const source = [
    "import Frame from 'react-frame-component';",
    "import HostPortal from './host';",
    "import Layout from './layout';",
    'function frameHead() {',
    `  host.push(<head>${viewport}</head>);`,
    `  return <>${viewport}</>;`,
    '}',
    'export const embedded = <Frame head={frameHead()} />;',
    `export const ordinaryPortal = <HostPortal head={<>${viewport}</>} />;`,
    `export const ordinaryLayout = <Layout head={<>${viewport}</>} />;`,
  ].join('\n');
  withProgram(
    '',
    {
      'Page.tsx': source,
      'host.tsx':
        "import {createPortal} from 'react-dom'; export default function HostPortal({head}) {return <><iframe />{createPortal(head,document.head)}</>}",
      'layout.tsx':
        "import {createPortal} from 'react-dom'; export function Embedded({head}) {return <iframe>{createPortal(head, ref.contentDocument.head)}</iframe>} export default function Layout({head}) {return <head>{head}</head>}",
    },
    (program) => {
      const file = program.getSourceFiles?.().find((entry) => path.basename(entry.fileName) === 'Page.tsx');
      assert.ok(file);
      const findings = analyzeFile(program, file).filter(({ ruleId }) => ruleId === 'a11y-viewport-zoom-disabled');
      assert.deepEqual(
        findings.map(({ line, column, contextualReason }) => [line, column, !!contextualReason]),
        [
          [5, 19, false],
          [6, 12, true],
          [9, 51, false],
          [10, 47, false],
        ],
      );
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});

test('host initializers and unused nested frame components preserve application viewport findings', () => {
  const portal = "import {createPortal} from 'react-dom'; ";
  const initialState = (initial: string) =>
    portal +
    `import {useState} from 'react'; export default function Frame({head}) {const [doc, setDoc] = useState(${initial}); return <iframe onLoad={event => setDoc(event.currentTarget.contentDocument)}>{doc && createPortal(head,doc.head)}</iframe>}`;
  const field = (initial: string) =>
    portal +
    `export default class Frame {frameHead = ${initial}; render() {const {head} = this.props; return <iframe onLoad={event => this.frameHead = event.currentTarget.contentDocument.head}>{createPortal(head,this.frameHead)}</iframe>}}`;
  const implementations = [
    ['HostState', initialState('document'), false],
    ['FrameState', initialState('null'), true],
    [
      'Aliased',
      initialState('frame.contentDocument').replace(
        'return <iframe',
        'const change = setDoc; change(document); return <iframe',
      ),
      false,
    ],
    ['HostField', field('document.head'), false],
    ['FrameField', field('null'), true],
    [
      'Nested',
      portal +
        'export default function Layout({head}) {function Unused({head,frame}) {return <iframe>{createPortal(head,frame.contentDocument.head)}</iframe>} return <head>{head}</head>}',
      false,
    ],
  ] as const;
  const files: Record<string, string> = {};
  const lines: string[] = [];
  for (const [name, implementation] of implementations) {
    files[name + '.tsx'] = implementation;
    lines.push(
      `import ${name} from './${name}';`,
      `export const use${name} = <${name} head={<><meta name="viewport" content="maximum-scale=1"/></>}/>;`,
    );
  }
  files['Page.tsx'] = lines.join('\n');
  withProgram(
    '',
    files,
    (program) => {
      const file = program.getSourceFiles?.().find((entry) => path.basename(entry.fileName) === 'Page.tsx');
      assert.ok(file);
      const viewports = analyzeFile(program, file).filter(({ ruleId }) => ruleId === 'a11y-viewport-zoom-disabled');
      assert.deepEqual(
        viewports.map(({ line, column, contextualReason }) => [line, column, !!contextualReason]),
        implementations.map(([, , expected], index) => [
          2 * index + 2,
          lines[2 * index + 1].indexOf('<meta') + 1,
          expected,
        ]),
      );
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});
