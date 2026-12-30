// Rule ids with a registered fix builder that no verification sample covers yet. This list is the
// to-do for
// `fix-verification-coverage.test.ts`: write a sample, add it to a case table, then remove the id
// here.
const liveDatabaseReason = 'a live-database finding with no source file, so verifyFix has nothing to scan';

const reviewVerificationReason =
  'requires review-level verification sample; the Go engine replays it in engine/internal/finish/sitefix';

const migrationReason = 'no command offers this edit: migration findings carry no fix';

const reasonsByRule = {
  'migration-index-not-concurrent': migrationReason,
  'migration-not-null-without-default': migrationReason,
  'migration-volatile-default': migrationReason,
  'migration-column-type-rewrite': migrationReason,
  'migration-set-not-null-scan': migrationReason,
  'migration-constraint-not-valid': migrationReason,
  'migration-constraint-without-index': migrationReason,
  'migration-breaking-drop': migrationReason,
  'migration-missing-lock-timeout': migrationReason,
  'migration-table-rewrite-command': migrationReason,
  'migration-mysql-table-copy': migrationReason,
  'migration-mysql-lock-unspecified': migrationReason,
  'migration-concurrent-in-transaction': migrationReason,
  'migration-breaking-rename': migrationReason,
  'db-unindexed-foreign-key': liveDatabaseReason,
  'db-missing-index': liveDatabaseReason,
  'db-slow-query-plan': liveDatabaseReason,
  'db-unused-index': liveDatabaseReason,
  'db-duplicate-index': liveDatabaseReason,
  'upload-client-filename': reviewVerificationReason,
  'weak-hash': reviewVerificationReason,
  'path-traversal': reviewVerificationReason,
  'open-redirect': reviewVerificationReason,
  'regex-from-input': reviewVerificationReason,

  'mysql-dynamic-query-text': reviewVerificationReason,
  'prisma-raw-unsafe-dynamic': reviewVerificationReason,
  'cors-credentials-any-origin': reviewVerificationReason,
  'storage-object-public-acl': reviewVerificationReason,
  'secret-in-log': reviewVerificationReason,
  'xml-external-entities': reviewVerificationReason,
  'insecure-cipher': reviewVerificationReason,
  'react-dangerously-set-inner-html': reviewVerificationReason,
  'dockerfile-runs-as-root': reviewVerificationReason,
  'dockerfile-add-remote-url': reviewVerificationReason,
  'react-fetch-in-effect-no-abort': reviewVerificationReason,
  'dom-listener-without-cleanup': reviewVerificationReason,
  'frontend-barrel-heavy-import': reviewVerificationReason,
  'express-missing-compression': reviewVerificationReason,
  'error-rethrown-without-cause':
    'the shared verification harness scans loose files without compiler options; a configured-project CLI test in error-values-semantics.test.ts covers approval, runtime cause, rescan, and byte stability',
  'a11y-html-missing-lang': 'offers a reviewed HTML edit covered by accessibility html-language tests',
  'throw-non-error':
    'requires a configured project snapshot and review-level approval; covered by error-values-semantics.test.ts and language-server.test.ts',
  'a11y-input-missing-autocomplete': 'offers a reviewed edit covered by accessibility email-autocomplete tests',
  'a11y-positive-tabindex': 'offers a reviewed HTML edit covered by accessibility positive-tabindex tests',
  'a11y-media-autoplay': 'offers a reviewed edit covered by accessibility media-autoplay tests',
};

export { reasonsByRule as notYetVerified };
