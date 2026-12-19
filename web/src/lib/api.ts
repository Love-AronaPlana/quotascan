/**
 * One fetch wrapper for the whole application. Every write carries the CSRF
 * token from the <meta> tag, and a 401 sends the browser back to /login.
 */

export class ApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

export function csrfToken(): string {
  const el = document.querySelector<HTMLMetaElement>('meta[name="csrf-token"]');
  return el?.content ?? '';
}

export function redirectToLogin(): never {
  window.location.assign('/login');
  // assign() does not stop the current task, so the caller must not continue.
  throw new ApiError('登录已过期，请重新登录', 401);
}

function errorMessage(data: unknown, status: number): string {
  if (data && typeof data === 'object' && 'error' in data) {
    const msg = (data as { error: unknown }).error;
    if (typeof msg === 'string' && msg !== '') return msg;
  }
  return `请求失败（HTTP ${status}）`;
}

export async function api<T>(method: string, url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (method !== 'GET' && method !== 'HEAD') {
    headers['X-CSRF-Token'] = csrfToken();
  }
  let payload: string | undefined;
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    payload = JSON.stringify(body);
  }

  let res: Response;
  try {
    res = await fetch(url, { method, headers, credentials: 'same-origin', body: payload });
  } catch {
    throw new ApiError('网络请求失败，请检查连接后重试', 0);
  }
  if (res.status === 401) redirectToLogin();

  const text = await res.text();
  let data: unknown = null;
  if (text !== '') {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!res.ok) throw new ApiError(errorMessage(data, res.status), res.status);
  return data as T;
}

/** The message to show for any thrown value. */
export function errText(e: unknown): string {
  if (e instanceof Error && e.message) return e.message;
  return String(e);
}
