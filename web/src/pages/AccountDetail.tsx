import { useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { ChevronRight, Pencil, RefreshCw } from 'lucide-react';
import { AccountDialog } from '../components/AccountDialog';
import { amounts, KIND_LABEL, PROVIDER_LABEL } from '../components/AccountCard';
import { TrendChart, type ChartUnit } from '../components/TrendChart';
import { Button, Notice, Segmented, Skeleton, StatusPill } from '../components/ui';
import { errText } from '../lib/api';
import { fmtAgo, fmtCNY, fmtInt, fmtTime, fmtUSD, hostOf } from '../lib/format';
import { useAccount, useHistory, useRefreshAccount, useSnapshots } from '../lib/queries';
import { toast } from '../lib/toast';
import type { Currency } from '../types';

const RANGES = [
  { value: '24', label: '24 小时', hours: 24 },
  { value: '168', label: '7 天', hours: 168 },
  { value: '720', label: '30 天', hours: 720 },
  { value: '8760', label: '1 年', hours: 8760 },
] as const;

type RangeValue = (typeof RANGES)[number]['value'];

function Stat({ label, value, sub, small }: { label: string; value: string; sub: string; small?: boolean }) {
  return (
    <article className="stat">
      <div className="stat-label">{label}</div>
      <div className={small ? 'stat-value stat-value-sm' : 'stat-value'}>{value}</div>
      <div className="stat-sub">{sub}</div>
    </article>
  );
}

function MissingAccount() {
  return (
    <Notice tone="danger">
      <div className="form-actions">
        <span>页面数据里没有账号 ID。</span>
        <a className="btn btn-secondary btn-sm" href="/">
          返回总览
        </a>
      </div>
    </Notice>
  );
}

export function AccountDetail({ id, currency }: { id: number | null; currency: Currency }) {
  // Hooks cannot be called conditionally, so a page without an account id is
  // rendered by a separate component that fetches nothing.
  if (id === null) return <MissingAccount />;
  return <AccountDetailView id={id} currency={currency} />;
}

function AccountDetailView({ id, currency }: { id: number; currency: Currency }) {
  const qc = useQueryClient();
  const account = useAccount(id);
  const [range, setRange] = useState<RangeValue>('720');
  const hours = RANGES.find((r) => r.value === range)?.hours ?? 720;
  const history = useHistory(id, hours);
  const snapshots = useSnapshots(id);
  const refresh = useRefreshAccount();
  const [editing, setEditing] = useState(false);

  if (account.isPending) {
    return (
      <>
        <div className="detail-head">
          <div style={{ flex: 1, minWidth: 200 }}>
            <Skeleton className="skeleton-line" />
            <div style={{ height: 10 }} />
            <Skeleton className="skeleton-line" />
          </div>
        </div>
        <section className="stats" aria-busy="true" aria-label="正在加载账号">
          {[0, 1, 2, 3].map((i) => (
            <div className="stat" key={i}>
              <Skeleton className="skeleton-line" />
              <div style={{ height: 12 }} />
              <Skeleton className="skeleton-line" />
            </div>
          ))}
        </section>
        <div className="panel">
          <div className="chart-wrap">
            <Skeleton className="skeleton-card" />
          </div>
        </div>
      </>
    );
  }

  if (account.isError) {
    return (
      <Notice tone="danger">
        <div className="form-actions">
          <span>读取账号失败：{errText(account.error)}</span>
          <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['account', id] })}>
            重试
          </Button>
          <a className="btn btn-secondary btn-sm" href="/">
            返回总览
          </a>
        </div>
      </Notice>
    );
  }

  const a = account.data;
  const amount = amounts(a, currency);
  const otherCurrency = currency === 'CNY' ? 'USD' : 'CNY';
  const otherLabel = otherCurrency === 'USD' ? '折合美元' : '折合人民币';
  const otherValue =
    otherCurrency === 'USD'
      ? fmtUSD(a.remaining_usd)
      : a.remaining_cny === null || a.remaining_cny === undefined
        ? '—'
        : fmtCNY(a.remaining_cny);
  const kindLabel = a.kind ? (KIND_LABEL[a.kind] ?? a.kind) : '—';
  const unit: ChartUnit = a.kind === 'tokens' ? 'tokens' : currency;
  const points = history.data?.points ?? [];
  const rows = snapshots.data ?? [];

  const onRefresh = () => {
    refresh.mutate(id, {
      onSuccess: (fresh) => {
        const text = amounts(fresh, currency).main;
        toast(fresh.snapshot_ok ? `${fresh.name}：${text}` : `${fresh.name} 抓取失败`, fresh.snapshot_ok ? 'ok' : 'error');
      },
      onError: (error) => toast(errText(error), 'error'),
    });
  };

  return (
    <>
      <nav className="crumbs" aria-label="面包屑">
        <a href="/">总览</a>
        <ChevronRight size={14} aria-hidden="true" />
        <span aria-current="page">{a.name}</span>
      </nav>

      <div className="detail-head">
        <div>
          <h2 className="detail-title">{a.name}</h2>
          <div className="detail-meta">
            <StatusPill account={a} />
            <span>
              {hostOf(a.base_url)} · {PROVIDER_LABEL[a.provider] ?? a.provider}
            </span>
            {a.secret_hint ? <code>{a.secret_hint}</code> : null}
            {a.notes ? <span>{a.notes}</span> : null}
          </div>
        </div>
        <div className="detail-actions">
          <Button onClick={onRefresh} busy={refresh.isPending} busyLabel="刷新中" disabled={!a.enabled}>
            <RefreshCw size={15} aria-hidden="true" />
            立即刷新
          </Button>
          <Button onClick={() => setEditing(true)}>
            <Pencil size={15} aria-hidden="true" />
            编辑
          </Button>
        </div>
      </div>

      {a.last_error ? (
        <div className="card-error" role="alert" style={{ marginBottom: 16 }}>
          {a.last_error}
        </div>
      ) : null}

      <section className="stats" aria-label="账号汇总">
        <Stat label="剩余额度" value={amount.main} sub={amount.alt || kindLabel} />
        <Stat
          label={otherLabel}
          value={otherValue}
          sub={a.cny_rate ? `汇率 ${a.cny_rate}` : '暂无汇率'}
          small
        />
        <Stat
          label="累计已用"
          value={a.kind === 'tokens' ? fmtInt(a.used_usd) + ' tokens' : fmtUSD(a.used_usd)}
          sub={kindLabel}
          small
        />
        <Stat
          label="最近更新"
          value={fmtAgo(a.snapshot_at)}
          sub={a.snapshot_at ? fmtTime(a.snapshot_at) : '尚未抓取'}
          small
        />
      </section>

      <section className="panel" aria-label="余额趋势">
        <header className="panel-head">
          <h2 className="panel-title">余额趋势</h2>
          <Segmented
            label="时间范围"
            value={range}
            onChange={setRange}
            options={RANGES.map((r) => ({ value: r.value, label: r.label }))}
          />
        </header>
        {history.isPending ? (
          <div className="chart-wrap">
            <Skeleton className="skeleton-card" />
          </div>
        ) : history.isError ? (
          <div className="chart-wrap">
            <Notice tone="danger">
              <div className="form-actions">
                <span>读取历史失败：{errText(history.error)}</span>
                <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['history', id] })}>
                  重试
                </Button>
              </div>
            </Notice>
          </div>
        ) : (
          <TrendChart
            points={points}
            unit={unit}
            note={
              hours > 336
                ? '超过 14 天的范围使用按小时聚合的数据，每个小时取最后一次成功抓取的值。'
                : undefined
            }
          />
        )}
      </section>

      <section className="panel" aria-label="最近记录">
        <header className="panel-head">
          <h2 className="panel-title">最近记录</h2>
        </header>
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th scope="col">时间</th>
                <th scope="col">结果</th>
                <th scope="col">剩余</th>
                <th scope="col">折合人民币</th>
                <th scope="col">说明</th>
              </tr>
            </thead>
            <tbody>
              {snapshots.isPending ? (
                <tr>
                  <td colSpan={5}>
                    <Skeleton className="skeleton-line" />
                  </td>
                </tr>
              ) : snapshots.isError ? (
                <tr>
                  <td colSpan={5}>
                    <div className="form-actions">
                      <span>读取记录失败：{errText(snapshots.error)}</span>
                      <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['snapshots', id] })}>
                        重试
                      </Button>
                    </div>
                  </td>
                </tr>
              ) : rows.length === 0 ? (
                <tr>
                  <td colSpan={5}>还没有记录</td>
                </tr>
              ) : (
                rows.map((row) => (
                  <tr key={row.id}>
                    <td className="num">{fmtTime(row.at)}</td>
                    <td>
                      <span className={row.ok ? 'pill pill-ok' : 'pill pill-danger'}>{row.ok ? '成功' : '失败'}</span>
                    </td>
                    <td className="num">{row.ok ? fmtUSD(row.remaining_usd) : '—'}</td>
                    <td className="num">{row.ok ? fmtCNY(row.remaining_cny) : '—'}</td>
                    <td>{row.ok ? '—' : row.error || ''}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <AccountDialog
        open={editing}
        onOpenChange={setEditing}
        account={a}
        onDeleted={() => {
          window.location.assign('/');
        }}
      />
    </>
  );
}
