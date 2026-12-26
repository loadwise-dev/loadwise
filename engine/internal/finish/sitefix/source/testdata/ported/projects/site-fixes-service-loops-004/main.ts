import { findEntry as find } from './lookup';
export async function load(ids: number[]) {
  return Promise.all(ids.map((id) => find(id)));
}
