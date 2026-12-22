declare const frame: HTMLIFrameElement;
frame.contentWindow!.postMessage('x', '*');