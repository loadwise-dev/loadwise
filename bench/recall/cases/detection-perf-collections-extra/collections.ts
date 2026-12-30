interface Customer {
  id: string;
  active: boolean;
}

export function matchCustomers(customerIds: string[], customers: Customer[]) {
  return customerIds.map((id) => customers.find((customer) => customer.id === id)); // expect: array-repeated-find
}

export function customerPositions(customerIds: string[], customers: Customer[]) {
  return customerIds.map((id) => customers.findIndex((customer) => id === customer.id)); // expect: array-repeated-find
}

export function findCustomer(id: string, customers: Customer[]) {
  return customers.find((customer) => customer.id === id); // clean: array-repeated-find
}

export function hasActiveCustomer(customers: Customer[]) {
  return customers.filter((customer) => customer.active).length > 0; // expect: filter-for-existence
}

export function activeCustomerCount(customers: Customer[]) {
  return customers.filter((customer) => customer.active).length; // clean: filter-for-existence
}

export function drain(queue: Customer[], dispatch: (customer: Customer) => void) {
  while (queue.length > 0) {
    const customer = queue.shift(); // expect: array-shift-in-fifo-drain
    if (customer) dispatch(customer);
  }
}

export function takeNext(queue: Customer[]) {
  return queue.shift(); // clean: array-shift-in-fifo-drain
}

export function trialCustomers(ids: string[]) {
  return ids.filter((id) => new RegExp('^trial-', 'i').test(id)); // expect: js-fixed-regexp-in-loop
}

export function matchingCustomers(ids: string[], patterns: string[]) {
  return ids.filter((id, index) => new RegExp(patterns[index], 'i').test(id)); // clean: js-fixed-regexp-in-loop
}

export function customerSnapshots(customers: Customer[]) {
  return customers.map((customer) => JSON.parse(JSON.stringify(customer))); // expect: json-roundtrip-clone
}

export function cloneCustomers(customers: Customer[]) {
  return customers.map((customer) => structuredClone(customer)); // clean: json-roundtrip-clone
}
