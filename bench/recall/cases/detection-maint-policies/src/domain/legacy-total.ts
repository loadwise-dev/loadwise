// expect: unreferenced-file
interface LegacyTicket {
  amount: number;
}

export function legacyTotal(ticket: LegacyTicket) {
  // expect-next: ts-suppression-without-reason
  // @ts-expect-error
  const fee = ticket.fee;
  // clean-next: ts-suppression-without-reason
  // @ts-expect-error The archived API returned a tax field omitted from the published interface.
  const tax = ticket.tax;
  return ticket.amount + fee + tax;
}
