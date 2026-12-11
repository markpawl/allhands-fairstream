export interface User {
  id: string;
  email: string;
}

export interface Wallet {
  id: string;
  kind: string;
  name: string;
  autoTopup: boolean;
  autoTopupPack: number;
  monthlyCapMicros: number | null;
  tokens: number;
}

export interface TrackResult {
  id: string;
  nodeId: string;
  nodeName: string;
  title: string;
  artistName: string;
  album: string | null;
  durationMs: number;
  streamUrl: string;
  available: boolean;
}

export interface ArtistNode {
  id: string;
  name: string;
  baseUrl: string;
  status: 'online' | 'offline';
  lastSyncAt: number | null;
  lastError: string | null;
}

export interface AuthorizeResult {
  authorized: boolean;
  held?: boolean;
  reason?: string;
  sessionId?: string;
  tokens: number;
  autoTopup: boolean;
}

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: init?.body ? { 'Content-Type': 'application/json' } : undefined,
    ...init,
  });

  const text = await res.text();
  const body = text ? JSON.parse(text) : {};

  if (!res.ok) {
    throw new ApiError(res.status, (body as { error?: string }).error ?? res.statusText);
  }
  return body as T;
}

const post = <T>(path: string, body: unknown) =>
  request<T>(path, { method: 'POST', body: JSON.stringify(body) });

export const api = {
  me: () => request<{ user: User; wallet: Wallet | null; walletError?: string }>('/api/me'),
  register: (email: string, password: string) => post<User>('/api/auth/register', { email, password }),
  login: (email: string, password: string) => post<User>('/api/auth/login', { email, password }),
  logout: () => post<{ status: string }>('/api/auth/logout', {}),

  search: (q: string) => request<{ results: TrackResult[] }>(`/api/search?q=${encodeURIComponent(q)}`),
  nodes: () => request<{ nodes: ArtistNode[] }>('/api/nodes'),

  topup: (tokens: number) => post<Wallet>('/api/listener/topup', { tokens }),
  autoTopup: (enabled: boolean, pack: number) =>
    post<Wallet>('/api/listener/auto-topup', { enabled, pack }),
  play: (trackId: string, sessionId: string) =>
    post<AuthorizeResult>('/api/play', { trackId, sessionId }),
  skip: (sessionId: string) =>
    post<{ released: boolean }>('/api/play/skip', { sessionId }),
};
