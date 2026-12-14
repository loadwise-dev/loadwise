import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { checkKubernetes } from '../../lib/security/files/kubernetes.js';
import { tempProject } from '../shared/temp-project.js';

test('legacy Kubernetes APIs are checked only for their supported workload kinds', () => {
  const privileged = '{ containers: [{ name: main, securityContext: { privileged: true } }] }';
  const podTemplate = `{ template: { spec: ${privileged} } }`;
  for (const [version, kind, count] of [
    ['apps/v1beta1', 'Deployment', 1],
    ['apps/v1beta2', 'DaemonSet', 1],
    ['extensions/v1beta1', 'ReplicaSet', 1],
    ['batch/v1beta1', 'CronJob', 1],
    ['extensions/v1beta1', 'StatefulSet', 0],
    ['vendor/v1beta1', 'Deployment', 0],
  ] as const) {
    const spec = kind === 'CronJob' ? `{ jobTemplate: { spec: ${podTemplate} } }` : podTemplate;
    const result = checkKubernetes(`apiVersion: ${version}\nkind: ${kind}\nspec: ${spec}`);
    assert.equal(result.findings.length, count, `${version} ${kind}`);
  }
});

test('an unreadable YAML file does not stop the infrastructure probe', (context) => {
  const root = tempProject(context, {
    'locked.yaml': 'apiVersion: v1\nkind: Pod\n',
    'pod.yaml': 'apiVersion: v1\nkind: Pod\nspec: {}\n',
  });
  const locked = path.join(root, 'locked.yaml');
  const read = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...args: Parameters<typeof read>) => {
    if (args[0] === locked) throw Object.assign(new Error('EBUSY: resource busy or locked'), { code: 'EBUSY' });
    return read(...args);
  });
  assert.equal(hasInfrastructureFiles(root), true);
  fs.rmSync(path.join(root, 'pod.yaml'));
  assert.equal(hasInfrastructureFiles(root), false);
});

test('an unreadable YAML file is skipped with a note instead of stopping the security scan', (context) => {
  const root = tempProject(context, {
    'locked.yaml': 'apiVersion: v1\nkind: Pod\n',
    'pod.yaml':
      'apiVersion: v1\nkind: Pod\nspec:\n  containers:\n    - name: main\n      securityContext: { privileged: true }\n',
  });
  const locked = path.join(root, 'locked.yaml');
  const read = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...args: Parameters<typeof read>) => {
    if (args[0] === locked) throw Object.assign(new Error('EBUSY: resource busy or locked'), { code: 'EBUSY' });
    return read(...args);
  });
  const notes = context.mock.method(console, 'error', () => undefined);
  const result = scanProjectFiles([root]);
  // The temporary project's package.json and pod.yaml are still scanned.
  assert.equal(result.scannedFiles, 2);
  assert.ok(result.findings.some((finding) => finding.ruleId === 'kubernetes-privileged-container'));
  assert.deepEqual(
    result.skippedFiles?.map(({ file, reason }) => [path.basename(file), reason]),
    [['locked.yaml', 'File could not be read during security file analysis.']],
  );
  assert.ok(notes.mock.calls.some((call) => String(call.arguments[0]).includes('locked.yaml')));
});

test('Kubernetes security review follows workload Pod specs and notes unrendered workloads', (context) => {
  const root = tempProject(context, {
    'workloads.yaml': [
      '# Documentation example: {{ .Values.preview }}',
      'apiVersion: apps/v1',
      'kind: Deployment',
      'metadata: { annotations: { example: "{{ .Values.preview }}" } }',
      'spec:',
      '  template:',
      '    spec:',
      '      initContainers:',
      '        - name: setup',
      '          securityContext: { privileged: true }',
      '      containers:',
      '        - name: main',
      '          securityContext: { privileged: "true" }',
      '---',
      'apiVersion: v1',
      'kind: Pod',
      'spec:',
      '  ephemeralContainers:',
      '    - name: inspect',
      '      securityContext:',
      '        privileged: true',
      '---',
      'apiVersion: vendor.example/v1',
      'kind: Deployment',
      'spec: { template: { spec: { containers: [{ securityContext: { privileged: true } }] } } }',
    ].join('\n'),
    'templates/pod.yaml': 'apiVersion: v1\nkind: Pod\nmetadata: {{ .Values.metadata }}\n',
  });
  const notes = context.mock.method(console, 'error', () => {});
  const report = scanProjectFiles([root]);
  const findings = report.findings.filter(({ ruleId }) => ruleId === 'kubernetes-privileged-container');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [10, 21],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason && !fix));
  assert.equal(report.skippedFiles, undefined);
  assert.equal(notes.mock.callCount(), 1);
  assert.match(
    String(notes.mock.calls[0]?.arguments[0]),
    /^Note: .*templates\/pod\.yaml: A Kubernetes workload template needs rendering before review\.$/,
  );
});

test('Kubernetes review keeps rendered documents when a sibling workload needs rendering', () => {
  const result = checkKubernetes(
    [
      '{{- if .Values.preview }}',
      'apiVersion: v1',
      'kind: Pod',
      '{{- end }}',
      '---',
      'apiVersion: v1',
      'kind: Pod',
      'spec: { containers: [{ securityContext: { privileged: true } }] }',
    ].join('\n'),
  );
  assert.deepEqual(
    result.findings.map(({ line }) => line),
    [8],
  );
  assert.match(result.coverageNote ?? '', /template/i);
});

test('Kubernetes review leaves unrendered or unparsable non-workload resources alone', () => {
  for (const text of [
    ['apiVersion: v1', 'kind: Service', 'metadata:', '  name: {{ include "chart.fullname" . }}'].join('\n'),
    [
      '{{- if .Values.config.enabled }}',
      'apiVersion: v1',
      'kind: ConfigMap',
      'data:',
      '  key: value',
      '{{- end }}',
    ].join('\n'),
    ['apiVersion: v1', 'kind: ConfigMap', 'data:', '  key: [unclosed'].join('\n'),
    ['apiVersion: v1', 'kind: {{ .Values.kind }}', 'spec: {}'].join('\n'),
  ]) {
    assert.deepEqual(checkKubernetes(text), { findings: [] }, text);
  }
  assert.match(
    checkKubernetes(['apiVersion: apps/v1', 'kind: Deployment', 'spec: [unclosed'].join('\n')).coverageNote ?? '',
    /could not be parsed/,
  );
});

test('a workload kind line after a long run of blank lines in an unparsable document is still found', () => {
  const blankLines = 64_000;
  for (const scale of [1, 2]) {
    const text =
      'apiVersion: apps/v1\nmetadata: [\n' + '\n'.repeat(blankLines * scale) + 'name: api\nkind: Deployment\nx: }';
    assert.match(checkKubernetes(text).coverageNote ?? '', /could not be parsed/, `scale ${scale}`);
  }
});

test('a Helm chart leaves the security exit code, baseline and bulk fixes unaffected', (context) => {
  const root = tempProject(
    context,
    {
      'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true, types: [] }, include: ['*.ts'] }),
      'index.ts': 'export const count = 1;\n',
      'charts/app/templates/service.yaml': [
        'apiVersion: v1',
        'kind: Service',
        'metadata:',
        '  name: {{ include "chart.fullname" . }}',
        'spec:',
        '  type: {{ .Values.service.type }}',
      ].join('\n'),
      'charts/app/templates/configmap.yaml': [
        '{{- if .Values.config.enabled }}',
        'apiVersion: v1',
        'kind: ConfigMap',
        'metadata:',
        '  name: {{ include "chart.fullname" . }}',
        'data:',
        '  key: value',
        '{{- end }}',
      ].join('\n'),
      'charts/app/templates/deployment.yaml': [
        'apiVersion: apps/v1',
        'kind: Deployment',
        'metadata:',
        '  name: {{ include "chart.fullname" . }}',
        'spec:',
        '  {{- if not .Values.autoscaling.enabled }}',
        '  replicas: {{ .Values.replicaCount }}',
        '  {{- end }}',
      ].join('\n'),
    },
    { isolate: false, prefix: 'loadwise-sec-helm-' },
  );
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const sec = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'sec', ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
  const scan = sec('--json');
  assert.equal(scan.status, 0, scan.stderr);
  assert.equal(JSON.parse(scan.stdout).skippedFiles, undefined);
  assert.match(scan.stderr, /deployment\.yaml: A Kubernetes workload template needs rendering/);
  assert.doesNotMatch(scan.stderr, /service\.yaml|configmap\.yaml/);
  const written = sec('--write-baseline');
  assert.equal(written.status, 0, written.stderr);
  assert.ok(fs.existsSync(path.join(root, 'loadwise-baseline.json')));
  const fixed = sec('--fix', '--yes');
  assert.equal(fixed.status, 0, fixed.stderr);
});
