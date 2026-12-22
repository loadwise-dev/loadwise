import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';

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
