import { useMemo, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { CreditCard, Plus, RefreshCw } from 'lucide-react';
import { AccountCard } from '../components/AccountCard';
import { AccountDialog } from '../components/AccountDialog';
import { Button, EmptyState, Notice, Segmented, Skeleton } from '../components/ui';
import { api, errText } from '../lib/api';
import { fmtCNY, fmtTime, fmtUSD, hostOf } from '../lib/format';
import { useAlerts, useInvalidateAccount, useSummary } from '../lib/queries';
import { toast } from '../lib/toast';
import type { AccountView } from '../types';

export const RULE_LABEL: Record<string, string> = {
  low_balance: '余额不足',
  burn_rate: '即将耗尽',
  fetch_fail: '抓取失败',
  auth_fail: '凭据失效',
};

function Stat({ label, value, sub, small }: { label: string; value: string; sub: string; small?: boolean }) {
  return (
    <article className="stat">
      <div className="stat-label">{label}</div>
      <div className={small ? 'stat-value stat-value-sm' : 'stat-value'}>{value}</div>
      <div className="stat-sub">{sub}</div>
    </article>
  );
}

function LoadingState() {
  return (
    <>
      <section className="stats" aria-busy="true" aria-label="正在加载汇总">
        {[0, 1, 2, 3].map((i) => (
          <div className="stat" key={i}>
            <Skeleton className="skeleton-line" />
            <div style={{ height: 12 }} />
            <Skeleton className="skeleton-line" />
          </div>
        ))}
      </section>
      <section className="cards" aria-busy="true" aria-label="正在加载账号">
        {[0, 1, 2].map((i) => (
          <Skeleton className="skeleton-card" key={i} />
        ))}
      </section>
    </>
  );
}

export function Dashboard() {
  const qc = useQueryClient();
  const invalidate = useInvalidateAccount();
  const summary = useSummary();
  const alerts = useAlerts();
  const [filter, setFilter] = useState('');
  const [adding, setAdding] = useState(false);
  const [progress, setProgress] = useState<string | null>(null);

  const accounts = useMemo(() => summary.data?.accounts ?? [], [summary.data]);
  const currency = summary.data?.display_currency ?? 'CNY';

  const hosts = useMemo(() => {
    const seen: string[] = [];
    for (const a of accounts) {
      const host = hostOf(a.base_url);
      if (!seen.includes(host)) seen.push(host);
    }
    return seen;
  }, [accounts]);
  const activeFilter = hosts.includes(filter) ? filter : '';
  const visible = activeFilter ? accounts.filter((a) => hostOf(a.base_url) === activeFilter) : accounts;

  const refreshAll = async () => {
    const targets = accounts.filter((a) => a.enabled);
    if (targets.length === 0) {
      toast('没有可刷新的账号');
      return;
    }
    let done = 0;
    let okCount = 0;
    for (const a of targets) {
      setProgress(`刷新中 ${done + 1}/${targets.length}`);
      try {
        const res = await api<{ account: AccountView }>('POST', `/api/accounts/${a.id}/refresh`);
        if (res.account.snapshot_ok) okCount += 1;
      } catch {
        // Counted as a failure below; the per-account error is already stored.
      }
      done += 1;
    }
    setProgress(null);
    invalidate();
    toast(`刷新完成：${okCount}/${targets.length} 成功`, okCount === targets.length ? 'ok' : 'error');
  };

  if (summary.isPending) return <LoadingState />;
  if (summary.isError) {
    return (
      <Notice tone="danger">
        <div className="form-actions">
          <span>读取账号失败：{errText(summary.error)}</span>
          <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['summary'] })}>
            重试
          </Button>
        </div>
      </Notice>
    );
  }

  const data = summary.data;
  const failing = accounts.filter((a) => a.enabled && a.last_error).length;
  const walletCount = data.wallet_count;
  const otherCurrency = currency === 'CNY' ? 'USD' : 'CNY';
  const otherLabel = otherCurrency === 'USD' ? '折合美元' : '折合人民币';
  const otherValue = otherCurrency === 'USD' ? fmtUSD(data.total_usd) : fmtCNY(data.total_cny);
  const alertRows = alerts.data ?? [];

  return (
    <>
      <section className="stats" aria-label="汇总">
        <Stat
          label="账户总余额"
          value={currency === 'CNY' ? fmtCNY(data.total_cny) : fmtUSD(data.total_usd)}
          sub={`${walletCount} 个钱包账号合计`}
        />
        <Stat label={otherLabel} value={otherValue} sub={`默认汇率 ${data.default_fx}`} small />
        <Stat
          label="账号"
          value={`${data.account_count} 个`}
          sub={failing > 0 ? `${failing} 个有错误` : '全部正常'}
          small
        />
        <Stat label="告警" value={`${data.firing_alerts} 条`} sub="余额、抓取、凭据" small />
      </section>

      <section className="toolbar">
        {hosts.length > 1 ? (
          <Segmented
            label="按站点筛选"
            value={activeFilter}
            onChange={setFilter}
            options={[
              { value: '', label: `全部 · ${accounts.length}` },
              ...hosts.map((host) => ({
                value: host,
                label: `${host} · ${accounts.filter((a) => hostOf(a.base_url) === host).length}`,
              })),
            ]}
          />
        ) : (
          <span />
        )}
        <div className="toolbar-right">
          <Button onClick={() => void refreshAll()} busy={progress !== null} busyLabel={progress ?? '全部刷新'}>
            <RefreshCw size={15} aria-hidden="true" />
            全部刷新
          </Button>
          <Button variant="primary" onClick={() => setAdding(true)}>
            <Plus size={16} aria-hidden="true" />
            添加账号
          </Button>
        </div>
      </section>

      {accounts.length === 0 ? (
        <EmptyState
          icon={<CreditCard size={28} />}
          title="还没有账号"
          text="添加一个 New API 或 Sub2API 账号，QuotaScan 会定时读取它的账户余额。"
          action={
            <Button variant="primary" onClick={() => setAdding(true)}>
              添加第一个账号
            </Button>
          }
        />
      ) : (
        <section className="cards" aria-label="账号列表">
          {visible.map((account) => (
            <AccountCard key={account.id} account={account} currency={currency} />
          ))}
        </section>
      )}

      <section className="panel" id="alerts" aria-live="polite" aria-label="当前告警" hidden={alertRows.length === 0} style={{ marginTop: 16 }}>
        <header className="panel-head">
          <h2 className="panel-title">当前告警</h2>
        </header>
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th scope="col">账号</th>
                <th scope="col">规则</th>
                <th scope="col">说明</th>
                <th scope="col">开始时间</th>
              </tr>
            </thead>
            <tbody>
              {alertRows.map((alert) => (
                <tr key={alert.id}>
                  <td>
                    <a href={`/accounts/${alert.account_id}`}>{alert.account_name}</a>
                  </td>
                  <td>
                    <span className="pill pill-danger">{RULE_LABEL[alert.rule] ?? alert.rule}</span>
                  </td>
                  <td>{alert.message}</td>
                  <td className="num">{fmtTime(alert.started_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <AccountDialog open={adding} onOpenChange={setAdding} account={null} />
    </>
  );
}
