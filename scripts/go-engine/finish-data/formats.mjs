// The tables the report formats (shared/formats) read: the package version SARIF and Checkstyle print, documentation
// links, CWE and WCAG tags, severity maps and the fallback files a file-less finding is attached to.
export default async function formats({ importLib }) {
  // Leaf modules first: a private binding is only exposed when this import is the module's first load.
  const impact = await importLib('shared/formats/finding-impact.js', ['impactRank']);
  const location = await importLib('shared/formats/finding-location.js', ['scanRootFallbackFiles']);
  const rows = await importLib('shared/formats/report-rows.js', ['incompleteReasonText']);
  const github = await importLib('shared/formats/github.js', ['commandNames', 'maxAnnotationsPerLevel']);
  const ci = await importLib('shared/formats/ci-consumers.js', ['gitlabSeverity', 'coverageSource']);
  const sarif = await importLib('shared/formats/sarif.js', [
    'sarifSchema',
    'fingerprintKey',
    'sourceRootId',
    'securitySeverityByImpact',
  ]);
  const { packageManifest } = await importLib('shared/package-root.js');
  const { repositoryUrl } = await importLib('shared/reporting/rule-docs.js');
  const { securityCwe } = await importLib('shared/formats/security-cwe.js');
  const { wcagCriteriaByRule } = await importLib('shared/rules/accessibility/wcag-criteria.js');
  const { noSourceConfigReason } = await importLib('shared/reporting/checker-names.js');
  return {
    toolVersion: packageManifest.version,
    repositoryUrl,
    sarifSchema: sarif.sarifSchema,
    fingerprintKey: sarif.fingerprintKey,
    sourceRootId: sarif.sourceRootId,
    securitySeverityByImpact: sarif.securitySeverityByImpact,
    securityCwe,
    wcagCriteriaByRule,
    scanRootFallbackFiles: location.scanRootFallbackFiles,
    noSourceConfigReason,
    incompleteReasonText: rows.incompleteReasonText,
    gitlabSeverity: ci.gitlabSeverity,
    coverageSource: ci.coverageSource,
    impactRank: impact.impactRank,
    unrankedImpact: impact.unrankedImpact,
    commandNames: github.commandNames,
    maxAnnotationsPerLevel: github.maxAnnotationsPerLevel,
  };
}
