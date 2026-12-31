import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { tempProject } from '../shared/temp-project.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';

function fixture(context: TestContext, files: FileMap): string {
  return tempProject(context, files, { isolate: false, prefix: 'loadwise rel polyglot ' });
}

test(
  'direct Python requests and Go HTTP handlers report missing request timeout policy',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'outbound.py': `import requests as req
import requests

def raw(url):
    first = req.get(url)
    second = requests.post(url, timeout=2)
    streaming = req.get(url, stream=True)
    return first, second, streaming

def wrapped(url, **options):
    return req.get(url, **options)

def shadowed(req, url):
    return req.get(url)
`,
      'outbound.go': `package example
import outbound "net/http"
func handler(w outbound.ResponseWriter, r *outbound.Request) {
    response, err := outbound.Get("https://example.test/")
    if err == nil { response.Body.Close() }
    request, _ := outbound.NewRequestWithContext(r.Context(), "GET", "https://example.test/", nil)
    outbound.DefaultClient.Do(request)
}
func unrelated(url string) {
    outbound.Get(url)
}
`,
    });
    const args = [packagePath('dist/bin/loadwise.js'), 'rel', 'polyglot', directory, '--json'];
    const defaultReport = spawnSync(process.execPath, args, { encoding: 'utf8' });
    assert.equal(defaultReport.status, 0, defaultReport.stderr);
    assert.deepEqual(JSON.parse(defaultReport.stdout).findings, []);
    assert.equal(JSON.parse(defaultReport.stdout).contextualFindingCount, undefined);

    // Listed contextual findings never count toward the exit code.
    const contextualReport = spawnSync(process.execPath, [...args, '--include-contextual'], { encoding: 'utf8' });
    assert.equal(contextualReport.status, 0, contextualReport.stderr);
    const { findings } = JSON.parse(contextualReport.stdout);
    assert.deepEqual(
      findings.map((finding: { file: string; line: number; ruleId: string }) => {
        return `${path.basename(finding.file)}:${finding.line}:${finding.ruleId}`;
      }),
      ['outbound.go:4:go-http-call-without-deadline', 'outbound.py:5:python-requests-without-timeout'],
    );
    assert.ok(findings.every((finding: { contextualReason?: string }) => Boolean(finding.contextualReason)));
  },
);
