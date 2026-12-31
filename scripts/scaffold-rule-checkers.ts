import type { ImpactLevel } from '../lib/shared/types.js';

export const scaffoldCheckers = ['perf', 'rel', 'maint', 'sec', 'a11y'] as const;
export type ScaffoldChecker = (typeof scaffoldCheckers)[number];

export interface RuleStarter {
  id: string;
  description: string;
  impact: ImpactLevel;
  // Zero-padded three-digit CWE numbers, as cweByRule of rules/security.json writes them. Security only.
  cwe: readonly string[];
}

// One sorted list or table in a rule data file that every new rule of the checker has to join.
interface RegistryTable {
  file: string;
  // A dotted path to the list.
  list: string;
  // The value of a table's entry; a plain list of ids has none.
  value?: (rule: RuleStarter) => unknown;
}

export interface CheckerPlan {
  name: string;
  docsGroup: string;
  reviewHeading: string;
  tables: readonly RegistryTable[];
  // Maintainability keeps its original pending-test stub; the other checkers get a failing placeholder.
  failingTestStub: boolean;
  manualSteps: readonly string[];
}

const ruleData = (name: string) => `engine/internal/ruledata/${name}.json`;

function standardTables(checker: string, ruleList: string): RegistryTable[] {
  const file = ruleData('rules/' + checker);
  return [
    { file, list: ruleList },
    { file, list: 'impactByRule', value: (rule) => rule.impact },
    { file, list: 'descriptionByRule', value: (rule) => rule.description },
  ];
}

const registeredDetector = (pillarFolder: string) => {
  const orderFile = pillarFolder === 'rel' ? 'analyze.go' : 'order.go';
  return `Write the rule and its Go test under engine/internal/rules/${pillarFolder}/. For a new rule.Register entry, add its Name under the matching hook in engine/internal/analyzers/${pillarFolder}/${orderFile}. Link a new package with a blank import in engine/internal/registry/.`;
};

const finalSteps = [
  'Rebuild the engine with npm run build:engine, which embeds the rule data.',
  'Replace the placeholder test with a positive and a control test.',
  'Fill in the docs page, then run npm run docs:rules (test/shared/docs-sync.test.ts requires the page and the README index to match the registry).',
];

export const checkerPlans: Readonly<Record<ScaffoldChecker, CheckerPlan>> = {
  maint: {
    name: 'maintainability',
    docsGroup: 'What gets checked',
    reviewHeading: 'How to review',
    tables: standardTables('maintainability', 'knownRules'),
    failingTestStub: false,
    manualSteps: [
      'Write the detector and its Go test under engine/internal/rules/maint/. Wire it into the matching check and review the scaffolded metadata in engine/internal/ruledata/rules/maintainability.json.',
      'Add a short before and after example under report, and an editor example under editor, in engine/internal/ruledata/examples/maintainability.json.',
      ...finalSteps,
    ],
  },
  perf: {
    name: 'performance',
    docsGroup: 'Source checks',
    reviewHeading: 'How to review or fix',
    tables: standardTables('performance', 'sourceRules'),
    failingTestStub: true,
    manualSteps: [
      registeredDetector('perf'),
      'Add an example of at most 6 lines to examples in engine/internal/ruledata/examples/performance.json (test/editor/performance-examples.test.ts requires one for every known rule).',
      'If the rule has an automatic fix, add its comment to whyComments in scripts/go-engine/finish-data/fixed-tables.json.',
      ...finalSteps,
    ],
  },
  rel: {
    name: 'reliability',
    docsGroup: 'Source rules',
    reviewHeading: 'How to review or fix',
    tables: standardTables('reliability', 'sourceRules'),
    failingTestStub: true,
    manualSteps: [
      registeredDetector('rel'),
      'Add an example of at most 6 lines to examples in engine/internal/ruledata/examples/reliability.json (test/editor/performance-examples.test.ts requires one for every reliability source rule).',
      ...finalSteps,
    ],
  },
  a11y: {
    name: 'accessibility',
    docsGroup: 'Rules',
    reviewHeading: 'How to review or fix',
    tables: [
      ...standardTables('accessibility', 'knownRules'),
      { file: ruleData('rules/accessibility'), list: 'wcagCriteriaByRule', value: () => [] },
    ],
    failingTestStub: true,
    manualSteps: [
      registeredDetector('a11y'),
      'Name the WCAG success criteria the rule relates to under wcagCriteriaByRule in engine/internal/ruledata/rules/accessibility.json; the scaffold added an empty list, which marks a best-practice rule (test/accessibility/wcag-criteria.test.ts requires an entry for every rule).',
      'Add a before and after example for JSX and for HTML to engine/internal/ruledata/examples/accessibility.json (test/editor/accessibility-examples.test.ts requires both).',
      ...finalSteps,
    ],
  },
  sec: {
    name: 'security',
    docsGroup: 'Rules',
    reviewHeading: 'How to review or fix',
    tables: [
      { file: ruleData('rules/security'), list: 'groups.phase5', value: () => ({ needs: 'syntax' }) },
      { file: ruleData('rules/security'), list: 'impactByRule', value: (rule) => rule.impact },
      { file: ruleData('rules/security'), list: 'descriptionByRule', value: (rule) => rule.description },
      { file: ruleData('rules/security'), list: 'cweByRule', value: (rule) => rule.cwe },
    ],
    failingTestStub: true,
    manualSteps: [
      registeredDetector('sec'),
      'The id was added to groups.phase5 in engine/internal/ruledata/rules/security.json with needs: syntax; move it to another group, or change needs, if the rule fits one.',
      'Add an example of a few lines that parses as TypeScript to examples in engine/internal/ruledata/examples/security.json (test/security/docs-sync.test.ts requires one for every security rule).',
      ...finalSteps,
    ],
  },
};
