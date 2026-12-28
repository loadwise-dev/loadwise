import { AuditService, Entry } from './audit.js';
export class Worker {
  constructor(private audit: AuditService) {}
  async record(entries: Entry[]) {
    for (const entry of entries) {
      // keep in order for the audit trail
      await this.audit.log(entry);
    }
  }
}
