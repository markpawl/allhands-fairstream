import { useCallback, useEffect, useRef, useState } from 'react';
import Hls from 'hls.js';
import { api, type AuthorizeResult, type TrackResult } from './api';

interface Props {
  track: TrackResult | null;
  onTokens: (tokens: number) => void;
  onHold: (track: TrackResult, verdict: AuthorizeResult) => void;
}

function clock(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '0:00';
  const m = Math.floor(seconds / 60);
  const s = Math.floor(seconds % 60);
  return `${m}:${s.toString().padStart(2, '0')}`;
}

export default function Player({ track, onTokens, onHold }: Props) {
  const audioRef = useRef<HTMLAudioElement>(null);
  const hlsRef = useRef<Hls | null>(null);
  const sessionRef = useRef<string | null>(null);

  const [playing, setPlaying] = useState(false);
  const [elapsed, setElapsed] = useState(0);
  const [duration, setDuration] = useState(0);
  const [status, setStatus] = useState('Pick a track to start');
  const [error, setError] = useState<string | null>(null);

  const teardown = useCallback(() => {
    hlsRef.current?.destroy();
    hlsRef.current = null;
    const session = sessionRef.current;
    sessionRef.current = null;
    // Hand the held token back; the server ignores this once the play counted.
    if (session) void api.skip(session).catch(() => {});
  }, []);

  useEffect(() => teardown, [teardown]);

  useEffect(() => {
    const release = () => {
      if (!sessionRef.current) return;
      navigator.sendBeacon(
        '/api/play/skip',
        new Blob([JSON.stringify({ sessionId: sessionRef.current })], { type: 'application/json' }),
      );
    };
    window.addEventListener('pagehide', release);
    return () => window.removeEventListener('pagehide', release);
  }, []);

  const start = useCallback(
    async (target: TrackResult) => {
      if (!target.available) {
        setError(`${target.nodeName} is unreachable right now — that track is not playable.`);
        return;
      }

      const audio = audioRef.current;
      if (!audio) return;

      teardown();
      setError(null);
      setElapsed(0);
      setStatus('Checking your play tokens…');

      const sessionId = crypto.randomUUID();
      let verdict: AuthorizeResult;
      try {
        verdict = await api.play(target.id, sessionId);
      } catch (err) {
        setStatus('Could not reach the index server.');
        setError(err instanceof Error ? err.message : 'Authorization failed');
        return;
      }

      onTokens(verdict.tokens);
      if (!verdict.authorized) {
        setStatus('Paused — out of tokens');
        onHold(target, verdict);
        return;
      }

      sessionRef.current = sessionId;
      const url = `${target.streamUrl}${target.streamUrl.includes('?') ? '&' : '?'}s=${sessionId}`;

      if (Hls.isSupported()) {
        const hls = new Hls({ enableWorker: true, lowLatencyMode: false });
        hls.loadSource(url);
        hls.attachMedia(audio);
        hls.on(Hls.Events.ERROR, (_e, data) => {
          if (!data.fatal) return;
          setError(`${target.nodeName} failed playback: ${data.details}`);
          setPlaying(false);
        });
        hlsRef.current = hls;
      } else {
        audio.src = url;
      }

      try {
        await audio.play();
        setStatus(`Streaming from ${target.nodeName}`);
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Playback blocked');
      }
    },
    [onHold, onTokens, teardown],
  );

  // App re-renders hand us new callback props, so guard on the mount instead:
  // one authorization per mounted track, and the parent remounts us (key) when
  // the listener retries.
  const started = useRef(false);
  useEffect(() => {
    if (!track || started.current) return;
    started.current = true;
    void start(track);
  }, [track, start]);

  function toggle() {
    const audio = audioRef.current;
    if (!audio || !track) return;
    if (audio.paused) {
      void audio.play();
    } else {
      audio.pause();
    }
  }

  function seek(event: React.MouseEvent<HTMLDivElement>) {
    const audio = audioRef.current;
    if (!audio || !Number.isFinite(audio.duration)) return;
    const rect = event.currentTarget.getBoundingClientRect();
    const ratio = Math.min(Math.max((event.clientX - rect.left) / rect.width, 0), 1);
    audio.currentTime = ratio * audio.duration;
  }

  const progress = duration > 0 ? (elapsed / duration) * 100 : 0;

  return (
    <footer className="player">
      <div className="player-art">{track ? track.title.slice(0, 2).toUpperCase() : '·'}</div>

      <div className="player-meta">
        <div className="player-title">{track ? track.title : 'Nothing playing'}</div>
        <div className="player-sub">
          {track ? [track.artistName, track.album].filter(Boolean).join(' · ') : 'Pick a track to start'}
        </div>
      </div>

      <div className="player-controls">
        <button className="play" onClick={toggle} disabled={!track} aria-label={playing ? 'Pause' : 'Play'}>
          {playing ? '❚❚' : '▶'}
        </button>
        <span className="time">{clock(elapsed)}</span>
        <div className="bar" onClick={seek} role="presentation">
          <div className="bar-fill" style={{ width: `${progress}%` }} />
        </div>
        <span className="time">{clock(duration)}</span>
      </div>

      <div className={error ? 'player-status error' : 'player-status'}>{error ?? status}</div>

      <audio
        ref={audioRef}
        preload="none"
        crossOrigin="anonymous"
        onPlay={() => setPlaying(true)}
        onPause={() => setPlaying(false)}
        onEnded={() => {
          setPlaying(false);
          setElapsed(0);
        }}
        onTimeUpdate={(e) => setElapsed(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => setDuration(e.currentTarget.duration)}
      />
    </footer>
  );
}
