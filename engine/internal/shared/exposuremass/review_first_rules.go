// The review-first findings: the reasons that keep them out of review-first. Kept in step with
// lib/shared/review-first-rules.ts, which the Node API and the GitHub Action use.
package exposuremass

// The secret scanners give this reason to a value in a known provider token format (AKIA, ghp_, sk_live_, xox,
// AIza, npm_, sk-proj-, a Twilio key with its context and the like) outside example, demo, test and fixture paths.
const ProviderTokenEvidence = "The value matches a known provider token format and is not a placeholder."

// ...and this one to a private key block whose body decodes to a whole key (DER, OpenSSH or OpenPGP), outside the
// same paths and not bound to a placeholder-like name.
const CompletePrivateKeyEvidence = "The private key block decodes to a complete key."
