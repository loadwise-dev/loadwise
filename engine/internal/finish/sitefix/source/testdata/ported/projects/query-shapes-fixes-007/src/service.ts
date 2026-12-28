import superagent from 'superagent';
export async function load(url: string) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      return await superagent.get(url).retry(3);
    } catch {}
  }
}