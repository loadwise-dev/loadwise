declare function record(error: unknown): void;
export async function a(url: string) {
  while (true) { try { return await fetch(url); } catch (error) { console.warn(error); } }
}
export async function b(url: string) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try { return await fetch(url); } catch (error) { record(error); }
  }
}