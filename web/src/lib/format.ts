const usdFmt = new Intl.NumberFormat('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
const cnyFmt = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
const intFmt = new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 });
const dateFmt = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});
const relativeFmt = new Intl.RelativeTimeFormat('zh-CN', { numeric: 'auto' });

type Num = number | null | undefined;

export function fmtUSD(v: Num): string {
  return v === null || v === undefined ? '—' : '$' + usdFmt.format(v);
}

export function fmtCNY(v: Num): string {
  return v === null || v === undefined ? '—' : '¥' + cnyFmt.format(v);
}

export function fmtInt(v: Num): string {
  return v === null || v === undefined ? '—' : intFmt.format(v);
}

export function fmtTime(unix: Num): string {
  if (!unix) return '—';
  const parts = dateFmt.formatToParts(new Date(unix * 1000));
  const get = (type: string) => parts.find((p) => p.type === type)?.value ?? '';
  return `${get('year')}-${get('month')}-${get('day')} ${get('hour')}:${get('minute')}`;
}

export function fmtAgo(unix: Num): string {
  if (!unix) return '从未';
  const diff = Math.floor(Date.now() / 1000) - unix;
  if (diff < 60) return '刚刚';
  if (diff < 3600) return relativeFmt.format(-Math.floor(diff / 60), 'minute');
  if (diff < 86400) return relativeFmt.format(-Math.floor(diff / 3600), 'hour');
  if (diff < 7 * 86400) return relativeFmt.format(-Math.floor(diff / 86400), 'day');
  return fmtTime(unix);
}

export function fmtBytes(n: number): string {
  if (!n) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i += 1;
  }
  return (i === 0 ? v : v.toFixed(1)) + ' ' + units[i];
}

export function fmtDuration(sec: number): string {
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d} 天 ${h} 小时`;
  if (h > 0) return `${h} 小时 ${m} 分`;
  return `${m} 分钟`;
}

export function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

const RULE_LABELS: Record<string, string> = {
  low_balance: '余额不足',
  burn_rate: '即将耗尽',
  fetch_fail: '抓取失败',
  auth_fail: '凭据失效',
};

// burn_hours_<n> is one rule per configured threshold, so its label carries
// the number instead of a fixed name.
export function ruleLabel(rule: string): string {
  if (rule.startsWith('burn_hours_')) return `${rule.slice('burn_hours_'.length)} 小时内用完`;
  return RULE_LABELS[rule] ?? rule;
}
