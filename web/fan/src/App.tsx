import { useCallback, useEffect, useState } from 'react';
import AuthScreen from './AuthScreen';
import Player from './Player';
import UpgradeDialog from './UpgradeDialog';
import {
  api,

  type ArtistNode,
  type AuthorizeResult,
  type TrackResult,
  type User,
  type Wallet,
} from './api';

interface Hold {
  track: TrackResult;
  verdict: AuthorizeResult;
}

export default function App() {
  const [user, setUser] = useState<User | null>(null);
  const [wallet, setWallet] = useState<Wallet | null>(null);
  const [booting, setBooting] = useState(true);

  const [query, setQuery] = useState('');
  const [results, setResults] = useState<TrackResult[]>([]);
  const [nodes, setNodes] = useState<ArtistNode[]>([]);

  const [current, setCurrent] = useState<TrackResult | null>(null);
  const [hold, setHold] = useState<Hold | null>(null);
  const [retryToken, setRetryToken] = useState(0);

  const handleTokens = useCallback(
    (tokens: number) => setWallet((w) => (w ? { ...w, tokens } : w)),
    [],
  );
  const handleHold = useCallback(
    (track: TrackResult, verdict: AuthorizeResult) => setHold({ track, verdict }),
    [],
  );

  const loadWallet = useCallback(async () => {
    const me = await api.me();
    setUser(me.user);
    setWallet(me.wallet);
  }, []);

  useEffect(() => {
    api
      .me()
      .then((me) => {
        setUser(me.user);
        setWallet(me.wallet);
      })
      .catch(() => setUser(null))
      .finally(() => setBooting(false));
  }, []);

  useEffect(() => {
    if (!user) return;
    const timer = setTimeout(() => {
      api.search(query).then((r) => setResults(r.results)).catch(() => setResults([]));
    }, 200);
    return () => clearTimeout(timer);
  }, [query, user]);

  useEffect(() => {
    if (!user) return;
    api.nodes().then((r) => setNodes(r.nodes)).catch(() => setNodes([]));
  }, [user]);

  function signedIn(email: string) {
    void loadWallet().catch(() => setUser({ id: 'unknown', email }));
  }

  async function signOut() {
    await api.logout().catch(() => {});
    setUser(null);
    setWallet(null);
    setCurrent(null);
  }

  function retryPlay() {
    setHold(null);
    if (!hold) return;
    // Nudge the player to re-run authorization for the same track.
    setCurrent(null);
    setRetryToken((n) => n + 1);
    setTimeout(() => setCurrent(hold.track), 0);
  }

  if (booting) {
    return <div className="boot">Loading…</div>;
  }

  if (!user) {
    return <AuthScreen onSignedIn={signedIn} />;
  }

  return (
    <div className="app">
      <header className="topbar">
        <div className="brand">Openwave</div>

        <input
          className="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Search tracks, artists, albums"
          aria-label="Search the catalog"
        />

        <div className={`wallet ${wallet?.tokens === 0 ? 'empty' : ''}`}>
          {wallet ? `${wallet.tokens} token${wallet.tokens === 1 ? '' : 's'}` : '…'}
        </div>

        <div className="nodes">
          {nodes.map((n) => (
            <span key={n.id} className={`node ${n.status}`} title={n.lastError ?? n.baseUrl}>
              <i /> {n.name}
            </span>
          ))}
        </div>

        <button className="link" onClick={signOut}>
          Sign out
        </button>
      </header>

      <main>
        <div className="catalog-head">
          <h1>{query ? 'Results' : 'Catalog'}</h1>
          <span className="muted">{results.length} tracks</span>
        </div>

        <ul className="tracks">
          {results.map((track) => (
            <li
              key={track.id}
              className={current?.id === track.id ? 'track active' : 'track'}
              onClick={() => setCurrent(track)}
            >
              <div className="art">{track.title.slice(0, 2).toUpperCase()}</div>
              <div className="track-meta">
                <div className="track-title">{track.title}</div>
                <div className="track-sub">{[track.artistName, track.album].filter(Boolean).join(' · ')}</div>
              </div>
              <span className="pill">{track.nodeName}</span>
              <span className="dur">
                {Math.floor(track.durationMs / 60000)}:{String(Math.floor((track.durationMs % 60000) / 1000)).padStart(2, '0')}
              </span>
              {!track.available && <span className="offline-pill">offline</span>}
            </li>
          ))}
          {results.length === 0 && <li className="empty">No tracks yet.</li>}
        </ul>
      </main>

      <Player
        key={`${current?.id ?? 'none'}-${retryToken}`}
        track={current}
        onTokens={handleTokens}
        onHold={handleHold}
      />

      {hold && (
        <UpgradeDialog
          track={hold.track}
          verdict={hold.verdict}
          onClose={() => setHold(null)}
          onRetry={retryPlay}
        />
      )}
    </div>
  );
}
