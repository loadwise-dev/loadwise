// The CWE weaknesses each security rule reports, emitted as SARIF `external/cwe/cwe-NNN` tags, the form
// GitHub code scanning reads. Ids are zero-padded to three digits as CodeQL writes them. Each rule names
// its most specific matching weakness first; a second id covers a distinct weakness the same rule
// also reports. MITRE definitions: https://cwe.mitre.org/data/definitions/<id>.html
// Keep sorted by rule id; test/shared/formats.test.ts checks that every security rule has an entry.
import { readRuleData } from '../rule-data.js';

const { cweByRule: securityCwe } = readRuleData<{ cweByRule: Record<string, readonly string[]> }>(
  'rules/security.json',
);

export { securityCwe };
