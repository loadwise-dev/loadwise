// Angular clocks. Positives start a timer or a window listener in a hook and never release it; negatives
// clear the timer in ngOnDestroy and keep the unlisten function for a DestroyRef callback.
import { Component, DestroyRef, Renderer2, inject } from '@angular/core';

declare function tick(): void;

@Component({ selector: 'app-clock', template: '<time></time>' })
export class ClockComponent {
  timer?: ReturnType<typeof setInterval>;
  constructor(private renderer: Renderer2) {
    // expect-next: angular-missing-cleanup
    this.renderer.listen('window', 'resize', tick);
  }
  ngOnInit() {
    // expect-next: angular-missing-cleanup
    this.timer = setInterval(tick, 1000);
  }
}

@Component({ selector: 'app-tidy-clock', template: '<time></time>' })
export class TidyClockComponent {
  timer?: ReturnType<typeof setInterval>;
  constructor(private renderer: Renderer2) {
    // clean-next: angular-missing-cleanup
    const unlisten = this.renderer.listen('window', 'resize', tick);
    inject(DestroyRef).onDestroy(unlisten);
  }
  ngOnInit() {
    // clean-next: angular-missing-cleanup
    this.timer = setInterval(tick, 1000);
  }
  ngOnDestroy() {
    clearInterval(this.timer);
  }
}
