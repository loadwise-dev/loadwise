// Audit logging for API keys. Positives write the secret through a pino logger that is not named like one; negatives log an identifier or a masked value.
import pino from 'pino';

const audit = pino();

function mask(value: string): string {
  return `${value.slice(0, 4)}...`;
}

export function rotateKey(accountId: string, apiKey: string): void {
  audit.info({ accountId, apiKey }); // expect: secret-in-log
  audit.info({ accountId, apiKey: mask(apiKey) }); // clean: secret-in-log
}

export function scopedAudit(accountId: string, token: string) {
  const scoped = audit.child({ accountId, token }); // expect: secret-in-log
  audit.child({ accountId }).info('session opened'); // clean: secret-in-log
  return scoped;
}
