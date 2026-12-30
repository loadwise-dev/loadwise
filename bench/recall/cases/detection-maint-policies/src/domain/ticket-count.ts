// clean: large-module clean-next: large-class clean: unreferenced-file
export class TicketCount {
  private tickets = 0;

  add() {
    this.tickets++;
  }

  /** @maintainabilityQuery */
  size() {
    return this.tickets; // clean: query-mutates-state
  }
}
