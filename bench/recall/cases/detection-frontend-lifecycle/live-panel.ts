// Lit panels that open a socket when attached. The positive never closes it; the negative closes it in
// disconnectedCallback.
import { LitElement } from 'lit';

export class LivePanel extends LitElement {
  socket?: WebSocket;
  connectedCallback() {
    super.connectedCallback();
    // expect-next: lit-missing-cleanup
    this.socket = new WebSocket('wss://example.test/live');
  }
}

export class ClosedLivePanel extends LitElement {
  socket?: WebSocket;
  connectedCallback() {
    super.connectedCallback();
    // clean-next: lit-missing-cleanup
    this.socket = new WebSocket('wss://example.test/live');
  }
  disconnectedCallback() {
    super.disconnectedCallback();
    this.socket?.close();
  }
}
