import { Component } from '@angular/core';

@Component({
  selector: 'app-inline',
  template: "<div><button (click)='go()'>Go</button></div>",
})
export class InlineComponent {
  go(): void {}
}

@Component({
  selector: 'app-backtick',
  template: `
    <form>
      <button>Submit é</button>
      <buttonish>no</buttonish>
    </form>
  `,
})
export class BacktickComponent {}
