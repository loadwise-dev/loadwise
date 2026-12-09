// Text output quotes scanned code: messages, file names and fix diffs. A control character in it, such as an escape
// sequence in a pull request's file, would be run by the terminal instead of shown, so text output prints a
// placeholder for each one. JSON, SARIF and saved reports keep the exact text.

import { styleTerminalLine } from './terminal-style.js';

// Every control character except a newline, a tab and the carriage return that ends a CRLF line. A carriage return
// inside a line would let the rest overwrite what precedes it. Bidi controls can reorder displayed locations.
const controlCharacters = /\r(?!\n|$)|[^\P{Cc}\n\t\r]|\p{Bidi_Control}/gu;

function terminalSafe(text: string): string {
  return text.replaceAll(controlCharacters, '\uFFFD');
}

function terminalPrinter(print: (line: string) => void): (line: string) => void {
  return (line) => print(styleTerminalLine(terminalSafe(line)));
}

function printTerminalLine(line: string): void {
  console.log(styleTerminalLine(terminalSafe(line)));
}

export { printTerminalLine, terminalPrinter, terminalSafe };
