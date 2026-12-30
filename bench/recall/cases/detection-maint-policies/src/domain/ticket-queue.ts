// expect: large-module expect-next: large-class
export class TicketQueue {
  private readonly tickets: string[] = [];
  private reads = 0;

  add(ticket: string) {
    this.tickets.push(ticket);
  }

  /** @maintainabilityQuery */
  size() {
    this.reads++; // expect: query-mutates-state
    return this.tickets.length;
  }

  next() {
    return this.tickets.shift();
  }
}
