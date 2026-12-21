export type Route = 'dashboard' | 'account' | 'settings' | 'status';
export type Currency = 'CNY' | 'USD';

/** The JSON block the Go server embeds in every authenticated page. */
export interface PageData {
  route: Route;
  accountId: number | null;
  currency: Currency;
  username: string;
  siteTitle: string;
  version: string;
  firingAlerts: number;
  path: string;
}

export type Provider = 'newapi' | 'sub2api';

export interface Account {
  id: number;
  name: string;
  provider: Provider;
  base_url: string;
  secret_hint: string;
  has_secret: boolean;
  login_email: string;
  login_password_hint: string;
  has_login_password: boolean;
  auth_mode: 'auto' | 'bearer' | 'raw';
  interval_sec: number;
  enabled: boolean;
  fx_mode: 'site' | 'custom' | 'default';
  fx_rate: number | null;
  low_balance: number | null;
  notes: string;
  created_at: number;
  updated_at: number;
  last_ok_at: number | null;
  last_error: string;
  last_error_at: number | null;
  fail_streak: number;
  next_run_at: number;
}

/** An account joined with its latest snapshot. Never carries a secret. */
export interface AccountView extends Account {
  snapshot_at: number | null;
  snapshot_ok: boolean;
  kind: '' | 'wallet' | 'subscription' | 'key_quota' | 'tokens';
  remaining_usd: number | null;
  used_usd: number | null;
  cny_rate: number | null;
  remaining_cny: number | null;
  snapshot_error: string;
  burn_per_hour_usd: number | null;
  hours_left: number | null;
}

export interface AccountInput {
  name: string;
  provider: Provider;
  base_url: string;
  secret: string;
  clear_secret: boolean;
  login_email: string;
  login_password: string;
  auth_mode: string;
  interval_sec: number;
  enabled: boolean;
  fx_mode: string;
  fx_rate: number | null;
  low_balance: number | null;
  notes: string;
}

export interface Summary {
  accounts: AccountView[];
  total_usd: number;
  total_cny: number;
  wallet_count: number;
  account_count: number;
  firing_alerts: number;
  display_currency: Currency;
  default_fx: number;
}

export interface HistoryPoint {
  at: number;
  ok: boolean;
  remaining_usd: number | null;
  remaining_cny: number | null;
}

export interface Snapshot {
  id: number;
  account_id: number;
  at: number;
  ok: boolean;
  kind: string;
  remaining_usd: number | null;
  used_usd: number | null;
  cny_rate: number | null;
  remaining_cny: number | null;
  error: string;
}

export interface Alert {
  id: number;
  account_id: number;
  account_name: string;
  rule: string;
  state: string;
  message: string;
  started_at: number;
  last_sent_at: number | null;
  resolved_at: number | null;
}

export interface Settings {
  site_title: string;
  display_currency: Currency;
  default_interval: number;
  default_fx: number;
  low_balance: number;
  burn_alert_hours: number[];
  fail_streak: number;
  alert_cooldown: number;
  notify_recover: boolean;
  recover_band_pct: number;
  recover_confirm: number;
  retention_days: number;
  retention_hourly_days: number;
  http_timeout: number;
}

export type ChannelKind =
  | 'webhook'
  | 'telegram'
  | 'feishu'
  | 'dingtalk'
  | 'wecom'
  | 'bark'
  | 'gotify'
  | 'smtp'
  | 'wxpusher';

export interface Channel {
  id: number;
  name: string;
  kind: ChannelKind;
  enabled: boolean;
  username: string;
  target: string;
  secret_hint: string;
  has_secret: boolean;
  min_severity: 'info' | 'warning' | 'critical';
  created_at: number;
  updated_at: number;
  last_sent_at: number | null;
  last_error: string;
  last_error_at: number | null;
}

export interface ChannelInput {
  name: string;
  kind: ChannelKind;
  enabled: boolean;
  endpoint: string;
  username: string;
  target: string;
  secret: string;
  clear_secret: boolean;
  min_severity: string;
}

export interface SystemInfo {
  version: string;
  uptime_sec: number;
  accounts: number;
  raw_snapshots: number;
  hourly_snapshots: number;
  oldest_snapshot: number | null;
  database_bytes: number;
  subscribers: number;
}

/** One account on the read-only live status page. */
export interface StatusAccount {
  id: number;
  name: string;
  provider: Provider;
  host: string;
  enabled: boolean;
  kind: '' | 'wallet' | 'subscription' | 'key_quota' | 'tokens';
  remaining_usd: number | null;
  remaining_cny: number | null;
  used_usd: number | null;
  cny_rate: number | null;
  snapshot_at: number | null;
  snapshot_ok: boolean;
  has_problem: boolean;
}

export interface StatusAlert {
  account_name: string;
  rule: string;
  message: string;
  started_at: number;
}

export interface StatusData {
  site_title: string;
  display_currency: Currency;
  updated_at: number;
  total_usd: number;
  total_cny: number;
  wallet_count: number;
  account_count: number;
  firing_alerts: number;
  alerts: StatusAlert[];
  accounts: StatusAccount[];
  refresh_seconds: number;
}
