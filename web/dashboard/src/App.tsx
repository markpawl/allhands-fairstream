import { useEffect, useState } from 'react';
import { api, type Statement, type Status, type TrackRow } from './api';

const money = (micros: number) => `$${(micros / 1_000_000).toFixed(2)}`;

const duration = (ms: number) => {
  const m = Math.floor(ms / 60000);
  const s = Math.floor((ms % 60000) / 1000);
  return `${m}:${s.toString().padStart(2, '0')}`;
};

export default function App() {
  const [status, setStatus] = useState<Status | null>(null);
  const [tracks, setTracks] = useState<TrackRow[]>([]);
  const [statement, setStatement] = useState<Statement | null>(null);
  const [period, setPeriod] = useState(() => new Date().toISOString().slice(0, 7));
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    Promise.all([api.status(), api.tracks()])
      .then(([s, t]) => {
        setStatus(s);
        setTracks(t.tracks);
      })
      .catch((err: Error) => setError(err.message));
  }, []);

  useEffect(() => {
    api
      .statement(period)
      .then(setStatement)
      .catch(() => setStatement(null));
  }, [period]);

  if (error) {
    return <div className="shell"><p className="error">Could not load this server: {error}</p></div>;
  }

  return (
    <div className="shell">
      <header>
        <div>
          <h1>{status?.node.name ?? 'Loading…'}</h1>
          <p className="muted">{status?.node.publicUrl}</p>
        </div>
        <span className={`badge ${status ? 'on' : 'off'}`}>
          {status ? 'serving' : 'unknown'}
        </span>
      </header>

      <section className="cards">
        <div className="card">
          <span className="label">Published tracks</span>
          <strong>{status?.tracks ?? '—'}</strong>
        </div>
        <div className="card">
          <span className="label">Plays this month</span>
          <strong>{statement?.totalPlays ?? '—'}</strong>
        </div>
        <div className="card">
          <span className="label">Earned this month</span>
          <strong>{statement ? money(statement.totalMicros) : '—'}</strong>
        </div>
        <div className="card">
          <span className="label">Queued reports</span>
          <strong className={status && status.outbox > 0 ? 'warn' : ''}>{status?.outbox ?? '—'}</strong>
        </div>
      </section>

      <section>
        <div className="section-head">
          <h2>Statement</h2>
          <input type="month" value={period} onChange={(e) => setPeriod(e.target.value)} />
        </div>

        {!status?.accountingOn && (
          <p className="muted">Accounting is not configured for this server.</p>
        )}

        <table>
          <thead>
            <tr>
              <th>Track</th>
              <th className="num">Plays</th>
              <th className="num">Listened</th>
              <th className="num">Earned</th>
            </tr>
          </thead>
          <tbody>
            {statement?.lines.map((line) => (
              <tr key={line.trackId}>
                <td className="mono">{line.title ?? line.trackId}</td>
                <td className="num">{line.plays}</td>
                <td className="num">{duration(line.totalMsPlayed)}</td>
                <td className="num">{money(line.amountMicros)}</td>
              </tr>
            ))}
            {(!statement || statement.lines.length === 0) && (
              <tr>
                <td colSpan={4} className="muted">No plays in this period.</td>
              </tr>
            )}
          </tbody>
        </table>
      </section>

      <section>
        <div className="section-head">
          <h2>Catalog</h2>
          <span className="muted">{tracks.filter((t) => !t.deleted).length} live</span>
        </div>
        <table>
          <thead>
            <tr>
              <th>Title</th>
              <th>Album</th>
              <th className="num">Length</th>
              <th>State</th>
            </tr>
          </thead>
          <tbody>
            {tracks.map((t) => (
              <tr key={t.id}>
                <td>{t.title}</td>
                <td className="muted">{t.album ?? '—'}</td>
                <td className="num">{duration(t.durationMs)}</td>
                <td>{t.deleted ? <span className="badge off">withdrawn</span> : <span className="badge on">live</span>}</td>
              </tr>
            ))}
            {tracks.length === 0 && (
              <tr>
                <td colSpan={4} className="muted">
                  Nothing published yet. Run: go run ./cmd/artist ingest -file track.flac -title … -artist …
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </section>
    </div>
  );
}
