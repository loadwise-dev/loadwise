// Angular cart with signals. Positives push into a signal's array and hand the same array back, or read a
// signal after an await in an async effect; negatives update with a copy and read before awaiting.
import { effect, signal } from '@angular/core';

export class CartComponent {
  readonly items = signal<string[]>([]);
  readonly coupon = signal('');

  constructor() {
    effect(async () => {
      await fetch('/api/cart/ready');
      console.info('coupon', this.coupon()); // expect: angular-async-effect-callback
    });
    effect(async () => {
      const code = this.coupon();
      const response = await fetch(`/api/coupons/${code}`);
      console.info('coupon checked', code, response.status); // clean: angular-async-effect-callback
    });
  }

  add(item: string) {
    this.items().push(item); // expect: angular-signal-mutated-in-place
    this.items.set(this.items());
  }

  addCopy(item: string) {
    this.items().push(item); // clean: angular-signal-mutated-in-place
    this.items.update((items) => [...items]);
  }
}
