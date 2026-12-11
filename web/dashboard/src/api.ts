export interface Status {
  node: { id: string; name: string; publicUrl: string };
  tracks: number;
  outbox: number;
  accountingOn: boolean;
}

export interface TrackRow {
  id: string;
  title: string;
  artistName: string;
  album: string | null;
  durationMs: number;
  updatedAt: number;
  deleted: boolean;
}

export interface StatementLine {
  trackId: string;
  title: string | null;
  plays: number;
  totalMsPlayed: number;
  amountMicros: number;
}

export interface Statement {
  serverId: string;
  period: string;
  lines: StatementLine[];
  totalPlays: number;
  totalMicros: number;
}

async function get<T>(path: string): Promise<T> {
  const res = await fetch(path, { credentials: 'same-origin' });
  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`);
  return (await res.json()) as T;
}

export const api = {
  status: () => get<Status>('/admin/status'),
  tracks: () => get<{ tracks: TrackRow[] }>('/admin/tracks'),
  statement: (period: string) => get<Statement>(`/admin/statement?period=${encodeURIComponent(period)}`),
};
