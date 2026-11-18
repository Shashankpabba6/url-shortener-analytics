export interface Link { id: number; code: string; url: string; custom: boolean; expires_at: string | null; created_at: string; clicks: number; short_url: string }
export interface Count { key: string; count: number }
export interface Stats { link: Link; total_clicks: number; unique_visitors: number; daily: Count[]; referrers: Count[]; devices: Count[]; browsers: Count[]; countries: Count[] }

const KEY = "snip.apiKey";
export const apiKey = {
  get: () => { try { return localStorage.getItem(KEY) ?? ""; } catch { return ""; } },
  set: (k: string) => { try { k ? localStorage.setItem(KEY, k) : localStorage.removeItem(KEY); } catch { /* ignore */ } },
};

export class ApiError extends Error { constructor(public status: number, msg: string) { super(msg); } }

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api${path}`, {
    method,
    headers: { "X-API-Key": apiKey.get(), ...(body ? { "Content-Type": "application/json" } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, data.error ?? res.statusText);
  return data as T;
}

export const api = {
  links: () => req<{ links: Link[] }>("GET", "/links"),
  create: (url: string, alias: string, expiresInDays: number) =>
    req<Link>("POST", "/links", { url, alias: alias || undefined, expires_in_days: expiresInDays || undefined }),
  stats: (code: string, days: number) => req<Stats>("GET", `/links/${code}/stats?days=${days}`),
  remove: (code: string) => req<void>("DELETE", `/links/${code}`),
};
