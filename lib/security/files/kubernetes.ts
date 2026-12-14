import { isMap, isScalar, isSeq, LineCounter, parseAllDocuments, visit as visitYaml } from 'yaml';
import type { Document } from 'yaml';
import type { FileFinding } from '../types/file-finding.js';

const podTemplate = ['spec', 'template', 'spec'];
const appsVersions = ['apps/v1', 'apps/v1beta2', 'extensions/v1beta1'];
const workloadPath: Readonly<Record<string, { versions: string[]; path: string[] }>> = {
  Pod: { versions: ['v1'], path: ['spec'] },
  ReplicationController: { versions: ['v1'], path: podTemplate },
  Deployment: { versions: [...appsVersions, 'apps/v1beta1'], path: podTemplate },
  ReplicaSet: { versions: [...appsVersions, 'apps/v1beta1'], path: podTemplate },
  DaemonSet: { versions: appsVersions, path: podTemplate },
  StatefulSet: { versions: ['apps/v1', 'apps/v1beta1', 'apps/v1beta2'], path: podTemplate },
  Job: { versions: ['batch/v1'], path: podTemplate },
  CronJob: { versions: ['batch/v1', 'batch/v1beta1'], path: ['spec', 'jobTemplate', ...podTemplate] },
};
const containers = ['containers', 'initContainers', 'ephemeralContainers'];
const kubernetesRule = 'kubernetes-privileged-container';
const helmMarker = /^\{\{\s*(?:-\s*)?(?:\.[\w$]|(?:include|template|if|with|range|end|else|define)\b)/;
// The indent excludes line breaks: `\s` would rescan a whole run of blank lines from every line start in it.
const workloadKindLine = new RegExp(
  `^[^\\S\\n]*["']?kind["']?\\s*:\\s*["']?(?:${Object.keys(workloadPath).join('|')})["']?\\s*(?:#.*)?$`,
  'm',
);

function isKubernetesCandidate(text: string): boolean {
  return (
    /(?:^|[\n{,])[^\S\n]*["']?apiVersion["']?\s*:/.test(text) && /(?:^|[\n{,])[^\S\n]*["']?kind["']?\s*:/.test(text)
  );
}

function at(node: unknown, keys: readonly string[]): unknown {
  let current = node;
  for (const key of keys) {
    if (!isMap(current)) return undefined;
    current = current.get(key, true);
  }
  return current;
}

function mapValue(node: unknown, key: string): unknown {
  return isMap(node) ? node.get(key) : undefined;
}

function hasUnrenderedHelmMap(document: Document, text: string): boolean {
  let found = false;
  // Bare Helm actions can parse as nested flow maps. Restrict the check to YAML map tokens
  // so comments and quoted text elsewhere do not mask coverage.
  visitYaml(document, {
    Map(_key, node) {
      const range = node.range;
      if (range && text.startsWith('{{', range[0]) && helmMarker.test(text.slice(range[0], range[1]))) {
        found = true;
        return visitYaml.BREAK;
      }
    },
  });
  return found;
}

function isTemplatedValue(value: unknown): boolean {
  return typeof value === 'string' && helmMarker.test(value.trimStart());
}

function isWorkloadKind(kind: unknown): boolean {
  return typeof kind === 'string' && Object.hasOwn(workloadPath, kind);
}

// An unparsed or unrendered document can still name its kind on a plain line, even when a
// template action folds into the parsed kind value.
function namesWorkload(document: Document, source: string): boolean {
  return isWorkloadKind(mapValue(document.contents, 'kind')) || workloadKindLine.test(source);
}

// Coverage gaps are notes, not skipped files: Helm charts and other templated YAML are common,
// and an unrendered template must not change the exit code, the baseline or bulk fixes.
function checkKubernetes(text: string): { findings: FileFinding[]; coverageNote?: string } {
  if (!isKubernetesCandidate(text)) return { findings: [] };
  const lineCounter = new LineCounter();
  // Operate only on the parse tree. Alias expansion and construction of tagged objects are unnecessary.
  const documents = parseAllDocuments(text, { lineCounter, prettyErrors: false });
  const mayContainTemplate = text.includes('{{');
  const findings: FileFinding[] = [];
  let needsRendering = false;
  let hasInvalidDocument = false;
  function inspectPod(pod: unknown, kind: string): void {
    for (const group of containers) {
      const entries = at(pod, [group]);
      if (!isSeq(entries)) continue;
      for (const container of entries.items) {
        const privileged = at(container, ['securityContext', 'privileged']);
        if (!isScalar(privileged)) continue;
        if (isTemplatedValue(privileged.value)) needsRendering = true;
        if (privileged.value !== true || !privileged.range) continue;
        const { line, col } = lineCounter.linePos(privileged.range[0]);
        findings.push({
          ruleId: kubernetesRule,
          line,
          column: col,
          message: `A Kubernetes ${kind} ${group} entry explicitly requests privileged execution. Review its need for host privileges.`,
          contextualReason: 'Some node administration or infrastructure workloads require privileged containers.',
        });
      }
    }
  }
  function visit(node: unknown) {
    const kind = mapValue(node, 'kind');
    const version = mapValue(node, 'apiVersion');
    if (isWorkloadKind(kind) && isTemplatedValue(version)) needsRendering = true;
    if (typeof kind !== 'string' || typeof version !== 'string') return;
    if (kind === 'List' && version === 'v1') {
      const items = at(node, ['items']);
      if (isSeq(items)) for (const item of items.items) visit(item);
      return;
    }
    if (!Object.hasOwn(workloadPath, kind)) return;
    const definition = workloadPath[kind];
    if (!definition.versions.includes(version)) return;
    inspectPod(at(node, definition.path), kind);
  }
  for (const [index, document] of documents.entries()) {
    const templated = mayContainTemplate && hasUnrenderedHelmMap(document, text);
    // A parse error can end the document range early, so read its source up to the next document.
    const source = text.slice(document.range?.[0] ?? 0, documents[index + 1]?.range?.[0] ?? text.length);
    if ((templated || document.errors.length) && namesWorkload(document, source)) {
      needsRendering ||= templated;
      hasInvalidDocument ||= !templated;
    }
    if (!document.errors.length) visit(document.contents);
  }
  const coverageNote = [
    needsRendering && 'A Kubernetes workload template needs rendering before review.',
    hasInvalidDocument && 'A Kubernetes workload YAML document could not be parsed.',
  ]
    .filter(Boolean)
    .join(' ');
  return {
    findings,
    ...(coverageNote && { coverageNote }),
  };
}

export { checkKubernetes, isKubernetesCandidate, kubernetesRule };
