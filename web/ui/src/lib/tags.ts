// Machine tag selectors as admins type them: "env=prod, team=db".

export function parseTags(s: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const pair of s.split(/[,\n]/)) {
    const i = pair.indexOf("=");
    if (i > 0) out[pair.slice(0, i).trim()] = pair.slice(i + 1).trim();
  }
  return out;
}

export function formatTags(tags?: Record<string, string>): string {
  return Object.entries(tags || {})
    .toSorted(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join(", ");
}
