import { DatabaseSync } from 'node:sqlite'; // expect: file-placement expect: data-access-boundary
import { renderCount } from '../http/report.controller.js'; // expect: folder-boundary
import { readCount } from '../data/tickets.js'; // clean: folder-boundary

export function ticketReport(path: string) {
  const database = new DatabaseSync(path);
  try {
    return renderCount(readCount(database));
  } finally {
    database.close();
  }
}
