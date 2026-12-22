export class B {
  total(items) {
    let sum = this.base;
    for (const item of items) sum += item.price * item.count;
    return sum > this.limit ? this.limit : sum;
  }
}
