import { StrictMode, useCallback, useEffect, useState, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import { api, apiKey, ApiError, type Link, type Stats } from "./api";
import { Breakdown, DailyChart } from "./Chart";
import "./styles.css";

function App() {
  const [key, setKey] = useState(apiKey.get());
  if (!key) return <KeyGate onKey={(k) => { apiKey.set(k); setKey(k); }} />;
  return <Dashboard onLogout={() => { apiKey.set(""); setKey(""); }} />;
}

function KeyGate({ onKey }: { onKey: (k: string) => void }) {
  const [k, setK] = useState("");
  return (
    <div className="center">
      <form className="panel gate" onSubmit={(e) => { e.preventDefault(); onKey(k.trim()); }}>
        <div className="brand"><span className="mark" /> Snip</div>
        <p className="muted">Short links with privacy-friendly analytics. Enter your API key to manage your links.</p>
        <input value={k} onChange={(e) => setK(e.target.value)} placeholder="API key" type="password" required autoFocus />
        <button className="btn primary">Continue</button>
      </form>
    </div>
  );
}

function Dashboard({ onLogout }: { onLogout: () => void }) {
  const [links, setLinks] = useState<Link[] | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(() => api.links().then((r) => setLinks(r.links)).catch((e) => {
    if (e instanceof ApiError && e.status === 401) onLogout(); else setError(e.message);
  }), [onLogout]);
  useEffect(() => { void load(); }, [load]);

  return (
    <div className="page">
      <header className="bar">
        <div className="brand"><span className="mark" /> Snip</div>
        <button className="btn ghost sm" onClick={onLogout}>Sign out</button>
      </header>
      <main className="wrap">
        <CreateForm onCreated={(l) => { setLinks((ls) => [l, ...(ls ?? [])]); setSelected(l.code); }} />
        {error && <p className="error">{error}</p>}
        <div className="layout">
          <section className="panel list">
            <h3>Your links</h3>
            {links?.length === 0 && <p className="muted">No links yet. Shorten your first one above.</p>}
            {links?.map((l) => (
              <button key={l.code} className={`row ${selected === l.code ? "on" : ""}`} onClick={() => setSelected(l.code)}>
                <span className="code">/{l.code}</span>
                <span className="dest">{l.url.replace(/^https?:\/\//, "")}</span>
                <span className="clicks">{l.clicks}</span>
              </button>
            ))}
          </section>
          {selected && <LinkStats code={selected} onDeleted={() => { setSelected(null); void load(); }} />}
        </div>
      </main>
    </div>
  );
}

function CreateForm({ onCreated }: { onCreated: (l: Link) => void }) {
  const [url, setUrl] = useState("");
  const [alias, setAlias] = useState("");
  const [days, setDays] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<Link | null>(null);
  const [copied, setCopied] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null); setCopied(false);
    try {
      const l = await api.create(url, alias, days);
      setCreated(l); setUrl(""); setAlias(""); onCreated({ ...l, clicks: 0 });
    } catch (err) { setError((err as Error).message); }
  }

  return (
    <form className="panel create" onSubmit={submit}>
      <input className="url" type="url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="Paste a long URL…" required />
      <input value={alias} onChange={(e) => setAlias(e.target.value)} placeholder="custom alias (optional)" pattern="[A-Za-z0-9_\-]{3,32}" />
      <select value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label="Expiry">
        <option value={0}>Never expires</option><option value={1}>1 day</option><option value={7}>7 days</option><option value={30}>30 days</option>
      </select>
      <button className="btn primary">Shorten</button>
      {error && <p className="error full">{error}</p>}
      {created && (
        <div className="created full">
          <a href={created.short_url} target="_blank" rel="noreferrer">{created.short_url}</a>
          <button type="button" className="btn ghost sm" onClick={() => navigator.clipboard?.writeText(created.short_url).then(() => setCopied(true))}>
            {copied ? "Copied ✓" : "Copy"}
          </button>
        </div>
      )}
    </form>
  );
}

function LinkStats({ code, onDeleted }: { code: string; onDeleted: () => void }) {
  const [days, setDays] = useState(30);
  const [s, setS] = useState<Stats | null>(null);
  useEffect(() => {
    setS(null);
    const load = () => api.stats(code, days).then(setS).catch(() => undefined);
    void load();
    const t = setInterval(load, 10000);   // live-ish: refresh while the panel is open
    return () => clearInterval(t);
  }, [code, days]);
  if (!s) return <section className="panel stats"><p className="muted">Loading…</p></section>;
  return (
    <section className="stats">
      <div className="panel">
        <div className="stats-head">
          <div>
            <a className="short" href={s.link.code ? `/${s.link.code}` : "#"} target="_blank" rel="noreferrer">/{s.link.code}</a>
            <div className="muted small dest-full">{s.link.url}</div>
            {s.link.expires_at && <div className="small warn">expires {new Date(s.link.expires_at).toLocaleDateString()}</div>}
          </div>
          <div className="range">
            {[7, 30, 90].map((d) => <button key={d} className={d === days ? "on" : ""} onClick={() => setDays(d)}>{d}d</button>)}
          </div>
        </div>
        <div className="kpis">
          <div><b>{s.total_clicks.toLocaleString()}</b><span className="muted small">clicks</span></div>
          <div><b>{s.unique_visitors.toLocaleString()}</b><span className="muted small">unique visitors / day</span></div>
        </div>
        <DailyChart data={s.daily} />
      </div>
      <div className="grid2">
        <Breakdown title="Referrers" rows={s.referrers} />
        <Breakdown title="Devices" rows={s.devices} />
        <Breakdown title="Browsers" rows={s.browsers} />
        <Breakdown title="Countries" rows={s.countries} />
      </div>
      <button className="btn danger sm" onClick={() => confirm(`Delete /${code}? It will stop redirecting immediately.`) && api.remove(code).then(onDeleted)}>
        Delete link
      </button>
    </section>
  );
}

createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);
