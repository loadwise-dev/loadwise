import test from 'node:test';
import assert from 'node:assert/strict';
import ts from 'typescript';
import { analyzeFunctions } from '../../lib/maintainability/quality/functions.js';

const values = Array.from({ length: 16 }, (_, index) => `s${index}: flag ? "short" : "long"`).join(',');
const content = Array.from({ length: 16 }, () => '<p>{flag ? "short" : "long"}</p>').join('');
function finding(source: string) {
  const file = ts.createSourceFile('view.tsx', source, ts.ScriptTarget.Latest, true);
  assert.equal(file.parseDiagnostics?.length, 0);
  const found = analyzeFunctions(file, 'view.tsx').find((row) => row.ruleId === 'high-branch-complexity');
  assert.ok(found, 'expected a high-branch-complexity finding');
  return found;
}

test('standalone data and static markup with one repeated selector are contextual', () => {
  for (const source of [
    `const labels = flag => ({${values}});`,
    `function catalog(kind) {const flag = kind === Mode.small; const titles={${values}}; return {titles};}`,
    `const intro = flag => <section>${content}</section>;`,
  ])
    assert.ok(finding(source).contextualReason);
});

test('operations, other decisions, dynamic attributes and other components keep their advisory', () => {
  for (const source of [
    `function labels(flag){saveDraft(); return {${values}};}`,
    `function labels(flag){const state = useState(); return {${values}};}`,
    `function labels(flag){if (!allowed) return {}; return {${values}};}`,
    `const labels = flag => ({${values}, state: enabled ? "ready" : "busy"});`,
    `const labels = flag => ({${values}, total: run()});`,
    `const view = flag => <button onClick={submit}>${content}</button>;`,
    `const view = flag => <Panel>${content}</Panel>;`,
  ])
    assert.equal(finding(source).contextualReason, undefined);
});

test('a memoized table of permission-gated static routes is contextual', () => {
  const source = `
    import { useMemo as memo } from 'react';
    import { useTranslation as useLabels } from 'react-i18next';
    export function useRoutes() {
      const { t: translate } = useLabels();
      return memo(() => [${permissionRoutes('translate')}], [translate, ${routePermissions}]);
    }
  `;
  assert.match(finding(source).contextualReason ?? '', /static routes/);
});

test('route tables retain their advisory when operation or translator provenance changes', () => {
  const imports = "import { useMemo } from 'react'; import { useTranslation } from 'react-i18next';";
  const source = (binding: string, table: string, parameters = '') => `
    ${imports}
    export function useRoutes(${parameters}) {
      ${binding}
      return useMemo(() => [${table}], [t, ${routePermissions}]);
    }
  `;
  for (const example of [
    source('const { t } = useTranslation();', permissionRoutes('recordAudit')),
    source('const { t } = useTranslation();', permissionRoutes('t'), 'useTranslation'),
    source('let { t } = useTranslation();', permissionRoutes('t')),
    source('const { t } = useTranslation();', permissionRoutes('t').replace('hasAccess1 ?', 'readAccess() ?')),
    source(
      'const { t } = useTranslation();',
      permissionRoutes('t', () => "'literal'"),
    ),
    source('const { t } = useTranslation(); function hasAccess1() { return true; }', permissionRoutes('t')),
    source('const { t } = useTranslation();', permissionRoutes('t')).replace('[t, enabled,', '[enabled,'),
    source('const { t } = useTranslation();', permissionRoutes('t')).replace('hasAccess14]);', ']);'),
  ]) {
    assert.equal(finding(example).contextualReason, undefined, example);
  }
});

test('a local const initialized with a mixed-label route table can be returned', () => {
  const source = `
    import { useMemo } from 'react';
    import { useTranslation } from 'react-i18next';
    function useRoutes() {
      const { t } = useTranslation();
      const routes = useMemo(() => [${permissionRoutes('t', (index, translated) => (index ? translated : "'Start'"))}], [t, ${routePermissions}]);
      return routes;
    }
  `;
  assert.match(finding(source).contextualReason ?? '', /static routes/);
  assert.equal(finding(source.replace('return routes;', 'return [];')).contextualReason, undefined);
});

const routePermissions = ['enabled', ...Array.from({ length: 15 }, (_, index) => `hasAccess${index}`)].join(', ');

function permissionRoutes(translator: string, labelFor = (_index: number, translated: string) => translated): string {
  return Array.from({ length: 15 }, (_, index) => {
    const permission = index === 0 ? 'enabled && hasAccess0' : `hasAccess${index}`;
    const label = labelFor(index, `${translator}('settings.${index}', 'Fallback')`);
    return `...(${permission} ? [{label: ${label}, to: '/settings/${index}'}] : [])`;
  }).join(', ');
}
