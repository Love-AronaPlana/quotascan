import { useEffect } from 'react';
import type { QueryClient } from '@tanstack/react-query';
import { keys } from './queries';

interface EventFrame {
  event?: string;
  data?: { account_id?: number };
}

/**
 * Subscribes to the server event stream and invalidates the queries a
 * balance change touches. Nothing is re-rendered wholesale, so an open
 * dialog and the keyboard focus survive an update.
 *
 * The stream is closed when the component unmounts and when the server
 * answers 401, so an expired session does not leave the browser retrying
 * forever in the background.
 */
export function useLiveUpdates(qc: QueryClient): void {
  useEffect(() => {
    if (typeof window.EventSource === 'undefined') return;
    let src: EventSource | null = null;
    let probe: number | undefined;
    let closed = false;

    const close = () => {
      closed = true;
      if (probe !== undefined) window.clearTimeout(probe);
      src?.close();
      src = null;
    };

    const connect = () => {
      if (closed) return;
      src = new EventSource('/api/events');
      src.onmessage = (ev) => {
        let frame: EventFrame;
        try {
          frame = JSON.parse(ev.data) as EventFrame;
        } catch {
          return;
        }
        if (frame.event !== 'account_updated') return;
        const id = typeof frame.data?.account_id === 'number' ? frame.data.account_id : undefined;
        void qc.invalidateQueries({ queryKey: keys.summary });
        void qc.invalidateQueries({ queryKey: keys.status });
        void qc.invalidateQueries({ queryKey: keys.alerts });
        if (id !== undefined) {
          void qc.invalidateQueries({ queryKey: ['account', id] });
          void qc.invalidateQueries({ queryKey: ['history', id] });
          void qc.invalidateQueries({ queryKey: ['snapshots', id] });
        }
      };
      src.onerror = () => {
        // EventSource retries on its own for network problems. An
        // authenticated stream that keeps failing is an expired session, so
        // check once and stop instead of reconnecting forever.
        src?.close();
        src = null;
        if (closed) return;
        probe = window.setTimeout(() => {
          fetch('/api/summary', { headers: { Accept: 'application/json' }, credentials: 'same-origin' })
            .then((res) => {
              if (res.status === 401) {
                close();
                window.location.assign('/login');
              } else if (!closed) {
                connect();
              }
            })
            .catch(() => {
              if (!closed) connect();
            });
        }, 3000);
      };
    };

    connect();
    return close;
  }, [qc]);
}
