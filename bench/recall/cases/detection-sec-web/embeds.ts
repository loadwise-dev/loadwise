// Angular and Lit views that render the page's URL fragment, with and without escaping.
import { ElementRef } from '@angular/core';
import { unsafeHTML } from 'lit/directives/unsafe-html.js';

export class AnchorBanner {
  constructor(private host: ElementRef) {}

  show() {
    this.host.nativeElement.innerHTML = decodeURIComponent(location.hash.slice(1)); // expect: dom-xss-sink
  }

  showText() {
    this.host.nativeElement.textContent = decodeURIComponent(location.hash.slice(1)); // clean: dom-xss-sink
  }
}

export function anchorTemplate() {
  return unsafeHTML(decodeURIComponent(location.hash.slice(1))); // expect: dom-xss-sink
}

export function noticeTemplate() {
  return unsafeHTML('<strong>Saved</strong>'); // clean: dom-xss-sink
}
