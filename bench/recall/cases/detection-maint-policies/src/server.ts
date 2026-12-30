import { createServer } from 'node:http';
import { ticketReport } from './domain/report.controller.js';

export { TicketQueue } from './domain/ticket-queue.js';
export { TicketCount } from './domain/ticket-count.js';

export const server = createServer((request, response) => {
  console.log('Report requested', request.url); // expect: stray-console
  if (request.url === '/tickets') return response.end(ticketReport('tickets.db'));
  response.writeHead(404);
  response.end(new Buffer('Unknown report')); // expect: deprecated-node-api
});
