// RFC 5646 §2.1 defines well-formed syntax independently of the current IANA registry. Its reserved and registered
// 4 to 8 letter primary subtags are left out: none is registered, so `lang="english"` is a mistake, not a language.
const irregularGrandfathered =
  /^(?:en-gb-oed|i-(?:ami|bnn|default|enochian|hak|klingon|lux|mingo|navajo|pwn|tao|tay|tsu)|sgn-(?:be-fr|be-nl|ch-de))$/i;
const privateUse = /^x(?:-[a-z0-9]{1,8})+$/i;
const languageTag =
  /^[a-z]{2,3}(?:-[a-z]{3}){0,3}(?:-[a-z]{4})?(?:-[a-z]{2}|-\d{3})?(?<variants>(?:-(?:[a-z0-9]{5,8}|\d[a-z0-9]{3}))*)(?<extensions>(?:-[0-9a-wy-z](?:-[a-z0-9]{2,8})+)*)(?:-x(?:-[a-z0-9]{1,8})+)?$/i;

function unique(subtags: string[]): boolean {
  return new Set(subtags).size === subtags.length;
}

export function wellFormedLanguageTag(tag: string): boolean {
  if (/[^a-z0-9-]/i.test(tag)) return false;
  if (irregularGrandfathered.test(tag) || privateUse.test(tag)) return true;
  const parts = languageTag.exec(tag.toLowerCase())?.groups;
  if (!parts) return false;
  return (
    unique(parts.variants.split('-').slice(1)) &&
    unique(parts.extensions.split('-').filter((part) => part.length === 1))
  );
}
