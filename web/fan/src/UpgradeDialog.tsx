import { useState } from 'react';
import { api, ApiError, type AuthorizeResult, type TrackResult } from './api';

const PACK = 20;

interface Props {
  track: TrackResult;
  verdict: AuthorizeResult;
  onClose: () => void;
  onRetry: () => void;
}

export default function UpgradeDialog({ track, verdict, onClose, onRetry }: Props) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function buy() {
    setBusy(true);
    setError(null);
    try {
      await api.topup(PACK);
      onRetry();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Top-up failed');
    } finally {
      setBusy(false);
    }
  }

  async function enableAuto() {
    setBusy(true);
    setError(null);
    try {
      await api.autoTopup(true, PACK);
      onRetry();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Could not enable auto top-up');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="scrim" role="dialog" aria-modal="true" aria-label="Out of play tokens">
      <div className="dialog">
        <h2>Out of play tokens</h2>
        <p>
          “{track.title}” needs 1 play token and you have {verdict.tokens}.
        </p>

        {error && <p className="error">{error}</p>}

        <button className="primary" onClick={buy} disabled={busy}>
          Buy {PACK} tokens
        </button>
        <button className="ghost" onClick={enableAuto} disabled={busy}>
          Auto top-up when empty
        </button>
        <button className="link" onClick={onClose} disabled={busy}>
          Not now
        </button>

        <p className="fineprint">
          One token buys one play. A play only counts once you have listened past the halfway point or
          30 seconds, whichever comes first — skip sooner and the token comes back.
        </p>
      </div>
    </div>
  );
}
