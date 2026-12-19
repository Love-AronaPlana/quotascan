import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from './api';
import type {
  AccountInput,
  AccountView,
  Alert,
  Channel,
  ChannelInput,
  HistoryPoint,
  Settings,
  Snapshot,
  StatusData,
  Summary,
  SystemInfo,
} from '../types';

/**
 * Query keys are plain arrays so a live event can invalidate a whole family
 * (`['account']`) without touching unrelated caches.
 */
export const keys = {
  summary: ['summary'] as const,
  account: (id: number) => ['account', id] as const,
  history: (id: number, hours: number) => ['history', id, hours] as const,
  snapshots: (id: number) => ['snapshots', id] as const,
  alerts: ['alerts'] as const,
  settings: ['settings'] as const,
  channels: ['channels'] as const,
  system: ['system'] as const,
  status: ['status'] as const,
};

export function useSummary() {
  return useQuery({ queryKey: keys.summary, queryFn: () => api<Summary>('GET', '/api/summary') });
}

/** Polls the read-only live status view. */
export function useStatus() {
  return useQuery({
    queryKey: keys.status,
    queryFn: () => api<StatusData>('GET', '/api/status'),
    refetchInterval: 10_000,
    refetchIntervalInBackground: false,
  });
}

export function useAccount(id: number) {
  return useQuery({
    queryKey: keys.account(id),
    queryFn: () => api<{ account: AccountView }>('GET', `/api/accounts/${id}`).then((r) => r.account),
  });
}

export function useHistory(id: number, hours: number) {
  return useQuery({
    queryKey: keys.history(id, hours),
    queryFn: () =>
      api<{ points: HistoryPoint[]; hours: number }>('GET', `/api/accounts/${id}/history?hours=${hours}`),
  });
}

export function useSnapshots(id: number, limit = 30) {
  return useQuery({
    queryKey: keys.snapshots(id),
    queryFn: () =>
      api<{ snapshots: Snapshot[] }>('GET', `/api/accounts/${id}/snapshots?limit=${limit}`).then(
        (r) => r.snapshots ?? [],
      ),
  });
}

export function useAlerts() {
  return useQuery({
    queryKey: keys.alerts,
    queryFn: () => api<{ alerts: Alert[] }>('GET', '/api/alerts?state=firing').then((r) => r.alerts ?? []),
  });
}

export function useSettings() {
  return useQuery({
    queryKey: keys.settings,
    queryFn: () => api<{ settings: Settings }>('GET', '/api/settings').then((r) => r.settings),
  });
}

export function useChannels() {
  return useQuery({
    queryKey: keys.channels,
    queryFn: () => api<{ channels: Channel[] }>('GET', '/api/channels').then((r) => r.channels ?? []),
  });
}

export function useSystem(enabled: boolean) {
  return useQuery({
    queryKey: keys.system,
    queryFn: () => api<SystemInfo>('GET', '/api/system'),
    enabled,
  });
}

/** Invalidates everything that depends on one account's balance. */
export function useInvalidateAccount() {
  const qc = useQueryClient();
  return (id?: number) => {
    void qc.invalidateQueries({ queryKey: keys.summary });
    void qc.invalidateQueries({ queryKey: keys.status });
    void qc.invalidateQueries({ queryKey: keys.alerts });
    if (id !== undefined) {
      void qc.invalidateQueries({ queryKey: ['account', id] });
      void qc.invalidateQueries({ queryKey: ['history', id] });
      void qc.invalidateQueries({ queryKey: ['snapshots', id] });
    } else {
      void qc.invalidateQueries({ queryKey: ['account'] });
      void qc.invalidateQueries({ queryKey: ['history'] });
      void qc.invalidateQueries({ queryKey: ['snapshots'] });
    }
  };
}

export function useRefreshAccount() {
  const invalidate = useInvalidateAccount();
  return useMutation({
    mutationFn: (id: number) =>
      api<{ account: AccountView }>('POST', `/api/accounts/${id}/refresh`).then((r) => r.account),
    onSuccess: (account) => invalidate(account.id),
  });
}

export function useSaveAccount() {
  const invalidate = useInvalidateAccount();
  return useMutation({
    mutationFn: ({ id, input }: { id: number | null; input: AccountInput }) =>
      id === null
        ? api<{ account: AccountView }>('POST', '/api/accounts', input).then((r) => r.account)
        : api<{ account: AccountView }>('PUT', `/api/accounts/${id}`, input).then((r) => r.account),
    onSuccess: (account) => invalidate(account.id),
  });
}

export function useDeleteAccount() {
  const invalidate = useInvalidateAccount();
  return useMutation({
    mutationFn: (id: number) => api<{ ok: boolean }>('DELETE', `/api/accounts/${id}`),
    onSuccess: () => invalidate(),
  });
}

export function useSaveSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: Settings) => api<{ settings: Settings }>('PUT', '/api/settings', input),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.settings });
      void qc.invalidateQueries({ queryKey: keys.summary });
      void qc.invalidateQueries({ queryKey: keys.status });
    },
  });
}

export function useSaveChannel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: number | null; input: ChannelInput }) =>
      id === null
        ? api<{ channel: Channel }>('POST', '/api/channels', input).then((r) => r.channel)
        : api<{ channel: Channel }>('PUT', `/api/channels/${id}`, input).then((r) => r.channel),
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.channels }),
  });
}

export function useDeleteChannel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<{ ok: boolean }>('DELETE', `/api/channels/${id}`),
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.channels }),
  });
}

export function useTestChannel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<{ ok: boolean }>('POST', `/api/channels/${id}/test`),
    onSettled: () => void qc.invalidateQueries({ queryKey: keys.channels }),
  });
}

export function useChangePassword() {
  return useMutation({
    mutationFn: (input: { current: string; new: string; confirm: string }) =>
      api<{ ok: boolean }>('POST', '/api/password', input),
  });
}

export function usePrune() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api<{ ok: boolean }>('POST', '/api/system/prune'),
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.system }),
  });
}
