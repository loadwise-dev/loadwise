export function hasLabel(label) {
  return typeof label === 'strnig'; // expect: invalid-typeof-comparison
}

export function isLabel(label) {
  return typeof label === 'string'; // clean: invalid-typeof-comparison
}

export function deliveryChannel(status) {
  // A second pair of parentheses would signal an intentional assignment.
  // prettier-ignore
  if (status = 'queued') return 'email'; // expect: assignment-in-condition
  return 'archive';
}

export function channelForStatus(status) {
  if (status === 'queued') return 'email'; // clean: assignment-in-condition
  return 'archive';
}

export function sumInvoices(invoices) {
  let total = 0;
  // expect-next: loop-index-past-length
  for (let i = 0; i <= invoices.length; i++) {
    total += invoices[i].amount;
  }
  return total;
}

export function invoiceTotal(invoices) {
  let total = 0;
  // clean-next: loop-index-past-length
  for (let i = 0; i < invoices.length; i++) {
    total += invoices[i].amount;
  }
  return total;
}
