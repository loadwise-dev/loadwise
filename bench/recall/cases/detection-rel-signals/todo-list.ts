// Lit todo list. The positive pushes into a @state array without reassigning it, so the element does not
// re-render; the negative pushes and then requests an update.
import { LitElement } from 'lit';
import { state } from 'lit/decorators.js';

export class TodoList extends LitElement {
  @state() items: string[] = [];

  add(title: string) {
    this.items.push(title); // expect: lit-state-mutated-in-place
  }

  addAndRender(title: string) {
    this.items.push(title); // clean: lit-state-mutated-in-place
    this.requestUpdate();
  }
}
