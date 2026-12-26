import { findEntry } from './lookup';
export async function load(ids: number[]) {
  return Promise.all(ids.map((id) => findEntry(id)));
}
