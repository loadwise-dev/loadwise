// clean: file-placement
export function renderCount(count: number) {
  return Buffer.from(JSON.stringify({ count })); // clean: deprecated-node-api
}
