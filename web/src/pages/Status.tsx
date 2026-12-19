import { useEffect, useState } from 'react';
import { Activity, AlertTriangle, RefreshCw } from 'lucide-react';
import { Button, Notice, Skeleton } from '../components/ui';
import { KIND_LABEL, PROVIDER_LABEL } from '../components/AccountCard';
import { errText } from '../lib/api';
import { fmtAgo, fmtCNY, fmtInt, fmtTime, fmtUSD } from '../lib/format';
import { useStatus, useSummary } from '../lib/queries';
import type { Currency } from '../types';

const RULE_LABEL: Record<string, string> = {
  low_balance: '余额不足',
  burn_rate: '即将耗尽',
  fetch_fail: '抓取失败',
  auth_fail: '凭据失效',
};

function amount(remainingUSD: number | null, remainingCNY: number | null, kind: string,
  currency: Currency): { main: string; alt: string } {
  if (remainingUSD === null || remainingUSD === undefined) return { main: '—', alt: '' };
  if (kind === 'tokens') return { main: fmtInt(remainingUSD) + ' tokens', alt: '' };
  const usd = fmtUSD(remainingUSD);
  const cny = remainingCNY === null || remainingCNY === undefined ? null : fmtCNY(remainingCNY);
  if (currency === 'CNY' && cny) return { main: cny, alt: usd };
  return { main: usd, alt: cny ?? '' };
}

/**
 * Read-only live view. It is meant to be opened from a notification: one
 * glance shows the balances, the alerts and how long ago the data changed.
 * It polls every ten seconds while the tab is visible.
 */
export function Status() {
  const query = useStatus();
  const summary = useSummary();
  const [secondsAgo, setSecondsAgo] = useState(0);

  useEffect(() => {
    setSecondsAgo(0);
    const timer = window.setInterval(() => setSecondsAgo((s) => s + 1), 1000);
    return () => window.clearInterval(timer);
  }, [query.dataUpdatedAt]);

  if (query.isPending) {
    return (
      <section className="cards" aria-busy="true" aria-label="正在加载实时状态">
        {[0, 1, 2].map((i) => <Skeleton className="skeleton-card" key={i} />)}
      </section>
    );
  }
  if (query.isError) {
    return (
      <Notice tone="danger">
        <div className="form-actions">
          <span>读取实时状态失败：{errText(query.error)}</span>
          <Button size="sm" onClick={() => void query.refetch()}>
            重试
          </Button>
        </div>
      </Notice>
    );
  }

  const data = query.data;
  const currency = data.display_currency;
  const other = currency === 'CNY' ? `${fmtUSD(data.total_usd)}` : `${fmtCNY(data.total_cny)}`;
  const healthy = summary.data
    ? summary.data.accounts.filter((a) => a.enabled && a.snapshot_ok).length
    : data.accounts.filter((a) => a.snapshot_ok).length;

  return (
    <>
      <section className="live-head">
        <div>
          <div className="live-title">
            <Activity size={18} aria-hidden="true" />
            实时状态
          </div>
          <div className="live-sub">
            每 {data.refresh_seconds} 秒自动刷新 · 数据更新于 {secondsAgo < 3 ? '刚刚' : `${secondsAgo} 秒前`}
          </div>
        </div>
        <Button size="sm" onClick={() => void query.refetch()} busy={query.isFetching} busyLabel="刷新中">
          <RefreshCw size={14} aria-hidden="true" />
          立即刷新
        </Button>
      </section>

      <section className="stats" aria-label="余额汇总">
        <article className="stat">
          <div className="stat-label">账户总余额</div>
          <div className="stat-value">
            {currency === 'CNY' ? fmtCNY(data.total_cny) : fmtUSD(data.total_usd)}
          </div>
          <div className="stat-sub">{other} · {data.wallet_count} 个钱包账号</div>
        </article>
        <article className="stat">
          <div className="stat-label">账号</div>
          <div className="stat-value stat-value-sm">{data.account_count} 个</div>
          <div className="stat-sub">{healthy} 个正常 · {data.account_count - healthy} 个需处理</div>
        </article>
        <article className="stat">
          <div className="stat-label">当前告警</div>
          <div className={data.firing_alerts > 0 ? 'stat-value stat-value-sm is-danger' : 'stat-value stat-value-sm'}>
            {data.firing_alerts} 条
          </div>
          <div className="stat-sub">余额、抓取、凭据</div>
        </article>
      </section>

      {data.firing_alerts > 0 ? (
        <section className="panel" aria-live="polite" aria-label="当前告警">
          <header className="panel-head">
            <h2 className="panel-title">
              <AlertTriangle size={15} aria-hidden="true" /> 当前告警
            </h2>
          </header>
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th scope="col">账号</th>
                  <th scope="col">规则</th>
                  <th scope="col">说明</th>
                  <th scope="col">开始</th>
                </tr>
              </thead>
              <tbody>
                {data.alerts.map((al, i) => (
                  <tr key={`${al.account_name}-${al.rule}-${i}`}>
                    <td>{al.account_name}</td>
                    <td><span className="pill pill-danger">{RULE_LABEL[al.rule] ?? al.rule}</span></td>
                    <td>{al.message}</td>
                    <td className="num" title={fmtAgo(al.started_at)}>{fmtTime(al.started_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      <section className="cards" aria-label="账号实时余额">
        {data.accounts.map((a) => {
          const value = amount(a.remaining_usd, a.remaining_cny, a.kind, currency);
          return (
            <article className="card" key={a.id}>
              <div className="card-head">
                <div>
                  <div className="card-title">{a.name}</div>
                  <div className="card-sub">
                    {a.host} · {PROVIDER_LABEL[a.provider] ?? a.provider}
                  </div>
                </div>
                <span className={a.has_problem ? 'pill pill-danger' : 'pill pill-ok'}>
                  {a.has_problem ? '异常' : '正常'}
                </span>
              </div>
              <div className="card-amount">
                <span className="card-amount-main">{value.main}</span>
                {value.alt ? <span className="card-amount-alt">{value.alt}</span> : null}
              </div>
              <div className="card-sub">
                {KIND_LABEL[a.kind] ?? a.kind ?? '—'}
                {a.cny_rate ? ` · 汇率 ${a.cny_rate}` : ''}
              </div>
              <div className="card-foot" title={fmtAgo(a.snapshot_at)}>
                快照 {a.snapshot_at ? fmtTime(a.snapshot_at) : '—'}
              </div>
            </article>
          );
        })}
      </section>
    </>
  );
}

