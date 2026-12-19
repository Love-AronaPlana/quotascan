import { useState } from 'react';
import { Pencil, RefreshCw } from 'lucide-react';
import { errText } from '../lib/api';
import { fmtAgo, fmtCNY, fmtInt, fmtUSD, hostOf } from '../lib/format';
import { useRefreshAccount } from '../lib/queries';
import { toast } from '../lib/toast';
import type { AccountView, Currency } from '../types';
import { AccountDialog } from './AccountDialog';
import { Button, StatusPill } from './ui';

export const KIND_LABEL: Record<string, string> = {
  wallet: '钱包余额',
  subscription: '订阅额度',
  key_quota: 'Key 配额',
  tokens: '代币额度',
};

export const PROVIDER_LABEL: Record<string, string> = {
  newapi: 'New API',
  sub2api: 'Sub2API',
};

/** Picks the amount to show first, based on the display currency. */
export function amounts(account: AccountView, currency: Currency): { main: string; alt: string } {
  if (account.remaining_usd === null || account.remaining_usd === undefined) return { main: '—', alt: '' };
  if (account.kind === 'tokens') return { main: fmtInt(account.remaining_usd) + ' tokens', alt: '' };
  const usd = fmtUSD(account.remaining_usd);
  const cny = account.remaining_cny === null || account.remaining_cny === undefined ? null : fmtCNY(account.remaining_cny);
  if (currency === 'CNY' && cny) return { main: cny, alt: usd };
  return { main: usd, alt: cny ?? '' };
}

/** Formats the estimated remaining lifetime at the current burn rate. */
function fmtLeft(hours: number): string {
  if (hours >= 24) return `${(hours / 24).toFixed(1)} 天后`;
  if (hours >= 1) return `${hours.toFixed(1)} 小时后`;
  return `${Math.max(1, Math.round(hours * 60))} 分钟后`;
}

/** One line with the 24-hour burn rate and the estimated time left. */
function burnLine(account: AccountView): string | null {
  if (!account.snapshot_ok || account.burn_per_hour_usd === null || account.burn_per_hour_usd === undefined) return null;
  const rate = Number(account.burn_per_hour_usd.toFixed(4)).toString();
  let text = `24 小时 $${rate}/小时`;
  if (account.hours_left !== null && account.hours_left !== undefined && account.hours_left > 0) {
    text += ` · 约 ${fmtLeft(account.hours_left)}用完`;
  }
  return text;
}

export function AccountCard({ account, currency }: { account: AccountView; currency: Currency }) {
  const [editing, setEditing] = useState(false);
  const refresh = useRefreshAccount();
  const amount = amounts(account, currency);
  const sub =
    account.kind && account.snapshot_ok
      ? (KIND_LABEL[account.kind] ?? account.kind) + (account.cny_rate ? ` · 汇率 ${account.cny_rate}` : '')
      : hostOf(account.base_url);
  const burn = burnLine(account);

  const onRefresh = () => {
    refresh.mutate(account.id, {
      onSuccess: (fresh) => {
        const text = amounts(fresh, currency).main;
        toast(fresh.snapshot_ok ? `${fresh.name}：${text}` : `${fresh.name} 抓取失败`, fresh.snapshot_ok ? 'ok' : 'error');
      },
      onError: (error) => toast(errText(error), 'error'),
    });
  };

  return (
    <article className={account.enabled ? 'card' : 'card is-paused'}>
      <div className="card-head">
        <div>
          <div className="card-title">
            <a href={`/accounts/${account.id}`}>{account.name}</a>
          </div>
          <div className="card-sub">
            {hostOf(account.base_url)} · {PROVIDER_LABEL[account.provider] ?? account.provider}
          </div>
        </div>
        <StatusPill account={account} />
      </div>
      <div className="card-amount">
        <span className="card-amount-main">{amount.main}</span>
        {amount.alt ? <span className="card-amount-alt">{amount.alt}</span> : null}
      </div>
      <div className="card-sub">{sub}</div>
      {burn ? <div className="card-sub card-burn">{burn}</div> : null}
      {account.last_error ? <div className="card-error">{account.last_error}</div> : null}
      <div className="card-foot">
        <span>{account.enabled ? `更新于 ${fmtAgo(account.snapshot_at)}` : '已停用，不会抓取'}</span>
        <div className="card-actions">
          <Button
            size="sm"
            onClick={onRefresh}
            busy={refresh.isPending}
            busyLabel="刷新中"
            disabled={!account.enabled}
            aria-label={`刷新 ${account.name}`}
          >
            <RefreshCw size={14} aria-hidden="true" />
            刷新
          </Button>
          <Button size="sm" onClick={() => setEditing(true)} aria-label={`编辑 ${account.name}`}>
            <Pencil size={14} aria-hidden="true" />
            编辑
          </Button>
        </div>
      </div>
      <AccountDialog open={editing} onOpenChange={setEditing} account={account} />
    </article>
  );
}
