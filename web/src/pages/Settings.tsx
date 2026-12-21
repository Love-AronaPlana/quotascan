import { useEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import * as Tabs from '@radix-ui/react-tabs';
import { Pencil, Plus, Send, Trash2 } from 'lucide-react';
import { ChannelDialog } from '../components/ChannelDialog';
import { Button, ConfirmDialog, EmptyState, Notice, Skeleton, SwitchField, TextField } from '../components/ui';
import { errText } from '../lib/api';
import { fmtBytes, fmtDuration, fmtInt, fmtTime } from '../lib/format';
import {
  useChangePassword,
  useChannels,
  useDeleteChannel,
  usePrune,
  useSaveSettings,
  useSettings,
  useSystem,
  useTestChannel,
} from '../lib/queries';
import { toast } from '../lib/toast';
import type { Channel, Settings as SettingsShape } from '../types';

const TABS = [
  { value: 'general', label: '通用' },
  { value: 'channels', label: '通知渠道' },
  { value: 'security', label: '安全' },
  { value: 'system', label: '系统' },
] as const;

const SEVERITY_LABEL: Record<string, string> = {
  info: '全部（含恢复通知）',
  warning: '警告及以上',
  critical: '仅严重',
};

const KIND_LABEL: Record<string, string> = {
  webhook: '通用 Webhook',
  telegram: 'Telegram',
  feishu: '飞书',
  dingtalk: '钉钉',
  wecom: '企业微信',
  bark: 'Bark',
  gotify: 'Gotify',
  smtp: '邮件（SMTP）',
  wxpusher: 'WxPusher',
};

function tabFromHash(): string {
  const hash = window.location.hash.replace(/^#/, '');
  return TABS.some((t) => t.value === hash) ? hash : 'general';
}

function GeneralTab() {
  const qc = useQueryClient();
  const settings = useSettings();
  const save = useSaveSettings();
  const formRef = useRef<HTMLFormElement>(null);
  const [dirty, setDirty] = useState(false);
  const [notifyRecover, setNotifyRecover] = useState(true);
  const [burnHours, setBurnHours] = useState<number[]>([]);
  const [inlineError, setInlineError] = useState('');

  useEffect(() => {
    if (settings.data) {
      setNotifyRecover(settings.data.notify_recover);
      setBurnHours(Array.isArray(settings.data.burn_alert_hours) ? settings.data.burn_alert_hours : []);
    }
  }, [settings.data]);

  if (settings.isPending) {
    return (
      <div className="panel">
        <div className="panel-body" style={{ padding: 16, display: 'grid', gap: 12 }}>
          {[0, 1, 2, 3].map((i) => (
            <Skeleton className="skeleton-line" key={i} />
          ))}
        </div>
      </div>
    );
  }
  if (settings.isError) {
    return (
      <Notice tone="danger">
        <div className="form-actions">
          <span>读取设置失败：{errText(settings.error)}</span>
          <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['settings'] })}>
            重试
          </Button>
        </div>
      </Notice>
    );
  }

  const s = settings.data;

  const submit = () => {
    const form = formRef.current;
    if (!form) return;
    if (!form.reportValidity()) return;
    const data = new FormData(form);
    const num = (name: string) => Number(data.get(name));
    const body: SettingsShape = {
      site_title: String(data.get('site_title') ?? '').trim(),
      display_currency: String(data.get('display_currency')) === 'USD' ? 'USD' : 'CNY',
      default_interval: num('default_interval'),
      default_fx: num('default_fx'),
      http_timeout: num('http_timeout'),
      low_balance: num('low_balance'),
      burn_alert_hours: burnHours,
      fail_streak: num('fail_streak'),
      alert_cooldown: num('alert_cooldown'),
      notify_recover: notifyRecover,
      recover_band_pct: num('recover_band_pct'),
      recover_confirm: num('recover_confirm'),
      retention_days: num('retention_days'),
      retention_hourly_days: num('retention_hourly_days'),
    };
    setInlineError('');
    if (burnHours.length < 1 || burnHours.length > 20) {
      setInlineError('剩余时长告警至少保留一个阈值，最多 20 个');
      return;
    }
    if (burnHours.some((hours) => !Number.isFinite(hours) || hours <= 0 || hours > 87600)) {
      setInlineError('剩余时长阈值需要是大于 0 且不超过 87600 的小时数');
      return;
    }
    if (new Set(burnHours.map((hours) => String(hours))).size !== burnHours.length) {
      setInlineError('剩余时长阈值不能重复');
      return;
    }
    save.mutate(body, {
      onSuccess: () => {
        setDirty(false);
        toast('设置已保存并立即生效', 'ok');
      },
      onError: (error) => setInlineError(errText(error)),
    });
  };

  return (
    <form
      ref={formRef}
      className="panel"
      autoComplete="off"
      key={JSON.stringify(s)}
      onChange={() => setDirty(true)}
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      <header className="panel-head">
        <h2 className="panel-title">显示与轮询</h2>
      </header>
      <div className="form-grid">
        <TextField label="站点标题" name="site_title" maxLength={40} required defaultValue={s.site_title} />
        <div className="field">
          <label className="field-label" htmlFor="settings-currency">
            显示币种
          </label>
          <select className="input" id="settings-currency" name="display_currency" defaultValue={s.display_currency}>
            <option value="CNY">人民币（CNY）</option>
            <option value="USD">美元（USD）</option>
          </select>
        </div>
        <TextField
          label="默认轮询间隔（秒）"
          name="default_interval"
          type="number"
          min={60}
          max={86400}
          step={1}
          required
          defaultValue={s.default_interval}
          hint="账号没有单独设置时使用，60 到 86400"
        />
        <TextField
          label="默认汇率（1 美元 = ? 人民币）"
          name="default_fx"
          type="number"
          min="0.0001"
          max={1000}
          step="0.0001"
          required
          defaultValue={s.default_fx}
          hint="站点没提供汇率、账号也没自定义时使用"
        />
        <TextField
          label="请求超时（秒）"
          name="http_timeout"
          type="number"
          min={3}
          max={120}
          step={1}
          required
          defaultValue={s.http_timeout}
        />
      </div>

      <header className="panel-head">
        <h2 className="panel-title">告警</h2>
      </header>
      <div className="form-grid">
        <TextField
          label="低余额阈值（美元）"
          name="low_balance"
          type="number"
          min={0}
          step="0.01"
          required
          defaultValue={s.low_balance}
          hint="账号可以单独覆盖"
        />
        <div className="field field-wide">
          <label className="field-label">剩余时长告警（小时）</label>
          <div className="burn-hours">
            {burnHours.map((hours, index) => (
              <div className="burn-hour-row" key={index}>
                <input
                  className="input"
                  type="number"
                  min="0.1"
                  max={87600}
                  step="0.1"
                  required
                  value={hours}
                  aria-label={`剩余时长阈值 ${index + 1}（小时）`}
                  onChange={(event) => {
                    const next = [...burnHours];
                    next[index] = Number(event.target.value);
                    setBurnHours(next);
                    setDirty(true);
                  }}
                />
                <span className="burn-hour-unit">小时</span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  aria-label={`删除阈值 ${index + 1}`}
                  disabled={burnHours.length <= 1}
                  onClick={() => {
                    setBurnHours(burnHours.filter((_, i) => i !== index));
                    setDirty(true);
                  }}
                >
                  <Trash2 size={14} />
                </Button>
              </div>
            ))}
          </div>
          <div className="burn-hours-actions">
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={() => {
                setBurnHours([...burnHours, 24]);
                setDirty(true);
              }}
            >
              <Plus size={14} /> 添加阈值
            </Button>
          </div>
          <span className="field-hint">
            按近 24 小时消耗速度估算，剩余时长低于任一阈值就告警；可配置多个，例如 72、24、6 小时。
          </span>
        </div>
        <TextField
          label="连续失败几次后告警"
          name="fail_streak"
          type="number"
          min={1}
          max={100}
          step={1}
          required
          defaultValue={s.fail_streak}
        />
        <TextField
          label="同一告警的冷却时间（秒）"
          name="alert_cooldown"
          type="number"
          min={60}
          max={604800}
          step={1}
          required
          defaultValue={s.alert_cooldown}
        />
        <TextField
          label="恢复余量（%）"
          name="recover_band_pct"
          type="number"
          min={0}
          max={50}
          step={1}
          required
          defaultValue={s.recover_band_pct}
          hint="恢复线 = 阈值 ×（1 + 余量）。默认 10% 时，6 小时阈值要回到 6.6 小时以上才算恢复，两者之间保持原状态不发消息"
        />
        <TextField
          label="恢复需连续确认几次采集"
          name="recover_confirm"
          type="number"
          min={1}
          max={10}
          step={1}
          required
          defaultValue={s.recover_confirm}
          hint="默认 2 次，按轮询间隔计算，10 分钟采集即需连续 20 分钟满足条件，防止一次抖动翻转状态"
        />
        <SwitchField
          label="告警恢复时也发送通知"
          checked={notifyRecover}
          onCheckedChange={(checked) => {
            setNotifyRecover(checked);
            setDirty(true);
          }}
        />
      </div>

      <header className="panel-head">
        <h2 className="panel-title">数据保留</h2>
      </header>
      <div className="form-grid">
        <TextField
          label="原始记录保留天数"
          name="retention_days"
          type="number"
          min={1}
          max={3650}
          step={1}
          required
          defaultValue={s.retention_days}
        />
        <TextField
          label="按小时聚合保留天数"
          name="retention_hourly_days"
          type="number"
          min={1}
          max={36500}
          step={1}
          required
          defaultValue={s.retention_hourly_days}
          hint="长周期趋势图使用这部分数据"
        />
      </div>

      {inlineError ? (
        <div className="form-grid">
          <span className="field-error span-2" role="alert">
            {inlineError}
          </span>
        </div>
      ) : null}

      <div className="save-bar">
        <Button type="submit" variant="primary" busy={save.isPending} busyLabel="保存中">
          保存设置
        </Button>
        <span className="form-note">{dirty ? '有未保存的修改' : '保存后立即生效，不需要重启'}</span>
      </div>
    </form>
  );
}

function ChannelsTab() {
  const qc = useQueryClient();
  const channels = useChannels();
  const test = useTestChannel();
  const remove = useDeleteChannel();
  const [editing, setEditing] = useState<Channel | null>(null);
  const [adding, setAdding] = useState(false);
  const [deleting, setDeleting] = useState<Channel | null>(null);

  const list = channels.data ?? [];

  return (
    <>
      <div className="panel">
        <header className="panel-head">
          <h2 className="panel-title">通知渠道</h2>
          <Button variant="primary" size="sm" onClick={() => setAdding(true)}>
            <Plus size={15} aria-hidden="true" />
            添加渠道
          </Button>
        </header>
        <p className="panel-note">
          默认使用通用 Webhook，QuotaScan 会 POST 一段 JSON。填写签名密钥后，请求会带上{' '}
          <code>X-QuotaScan-Signature</code> 头，算法是 HMAC-SHA256，签名内容为 <code>时间戳.请求体</code>。
        </p>
        {channels.isPending ? (
          <div style={{ padding: 16, display: 'grid', gap: 12 }}>
            {[0, 1].map((i) => (
              <Skeleton className="skeleton-line" key={i} />
            ))}
          </div>
        ) : channels.isError ? (
          <div style={{ padding: 16 }}>
            <Notice tone="danger">
              <div className="form-actions">
                <span>读取通知渠道失败：{errText(channels.error)}</span>
                <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['channels'] })}>
                  重试
                </Button>
              </div>
            </Notice>
          </div>
        ) : list.length === 0 ? (
          <EmptyState small text="还没有通知渠道，添加一个 Webhook 后告警会推送到那里。" />
        ) : (
          list.map((channel) => {
            const meta = [
              KIND_LABEL[channel.kind] ?? channel.kind,
              channel.secret_hint,
              channel.target,
              channel.last_error ? `上次发送失败：${channel.last_error}` : '',
            ]
              .filter(Boolean)
              .join(' · ');
            return (
              <div className="channel" key={channel.id}>
                <div className="channel-main">
                  <div className="channel-name">
                    <span>{channel.name}</span>
                    <span className={channel.enabled ? 'pill pill-ok' : 'pill pill-muted'}>
                      {channel.enabled ? '启用' : '停用'}
                    </span>
                    <span className="pill pill-muted">最低级别：{SEVERITY_LABEL[channel.min_severity] ?? channel.min_severity}</span>
                  </div>
                  <div className="channel-meta">{meta}</div>
                </div>
                <div className="channel-actions">
                  <Button
                    size="sm"
                    onClick={() =>
                      test.mutate(channel.id, {
                        onSuccess: () => toast('测试消息已发送', 'ok'),
                        onError: (error) => toast(errText(error), 'error'),
                      })
                    }
                    busy={test.isPending && test.variables === channel.id}
                    busyLabel="发送中"
                  >
                    <Send size={14} aria-hidden="true" />
                    测试
                  </Button>
                  <Button size="sm" onClick={() => setEditing(channel)}>
                    <Pencil size={14} aria-hidden="true" />
                    编辑
                  </Button>
                  <Button variant="danger" size="sm" onClick={() => setDeleting(channel)}>
                    <Trash2 size={14} aria-hidden="true" />
                    删除
                  </Button>
                </div>
              </div>
            );
          })
        )}
      </div>

      <ChannelDialog open={adding} onOpenChange={setAdding} channel={null} />
      <ChannelDialog open={editing !== null} onOpenChange={(open) => !open && setEditing(null)} channel={editing} />
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="删除渠道"
        text={deleting ? `删除「${deleting.name}」？` : ''}
        confirmText="删除"
        danger
        busy={remove.isPending}
        onConfirm={() => {
          if (!deleting) return;
          remove.mutate(deleting.id, {
            onSuccess: () => {
              toast('渠道已删除', 'ok');
              setDeleting(null);
            },
            onError: (error) => toast(errText(error), 'error'),
          });
        }}
      />
    </>
  );
}

function SecurityTab() {
  const change = useChangePassword();
  const formRef = useRef<HTMLFormElement>(null);
  const [inlineError, setInlineError] = useState('');

  const submit = () => {
    const form = formRef.current;
    if (!form || !form.reportValidity()) return;
    const data = new FormData(form);
    const body = {
      current: String(data.get('current') ?? ''),
      new: String(data.get('new') ?? ''),
      confirm: String(data.get('confirm') ?? ''),
    };
    setInlineError('');
    change.mutate(body, {
      onSuccess: () => {
        form.reset();
        toast('密码已修改，其他设备的登录已失效', 'ok');
      },
      onError: (error) => setInlineError(errText(error)),
    });
  };

  return (
    <>
      <form
        ref={formRef}
        className="panel"
        autoComplete="off"
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        <header className="panel-head">
          <h2 className="panel-title">修改密码</h2>
        </header>
        <div className="form-grid">
          <TextField label="当前密码" name="current" type="password" autoComplete="current-password" required wide />
          <TextField
            label="新密码"
            name="new"
            type="password"
            autoComplete="new-password"
            minLength={8}
            required
            hint="至少 8 位，修改后其他设备的登录会失效"
          />
          <TextField
            label="确认新密码"
            name="confirm"
            type="password"
            autoComplete="new-password"
            minLength={8}
            required
          />
          {inlineError ? (
            <span className="field-error span-2" role="alert">
              {inlineError}
            </span>
          ) : null}
        </div>
        <div className="form-grid">
          <div className="form-actions span-2">
            <Button type="submit" variant="primary" busy={change.isPending} busyLabel="修改中">
              修改密码
            </Button>
          </div>
        </div>
      </form>

      <div className="panel">
        <header className="panel-head">
          <h2 className="panel-title">凭据保护</h2>
        </header>
        <p className="panel-note" style={{ borderBottom: 0 }}>
          账号凭据使用 AES-256-GCM 加密后存入数据库，密钥由 <code>QUOTASCAN_MASTER_KEY</code>{' '}
          指定或首次启动时生成。页面和接口只返回脱敏后的提示（例如 <code>sk-…7b21</code>），不会回显明文。日志里也不会出现凭据。
        </p>
      </div>
    </>
  );
}

function SystemTab() {
  const qc = useQueryClient();
  const system = useSystem(true);
  const prune = usePrune();

  const rows: Array<[string, string]> = system.data
    ? [
        ['版本', system.data.version],
        ['已运行', fmtDuration(system.data.uptime_sec)],
        ['账号数', String(system.data.accounts)],
        ['原始记录', `${fmtInt(system.data.raw_snapshots)} 条`],
        ['按小时聚合', `${fmtInt(system.data.hourly_snapshots)} 条`],
        ['最早记录', system.data.oldest_snapshot ? fmtTime(system.data.oldest_snapshot) : '—'],
        ['数据库大小', fmtBytes(system.data.database_bytes)],
        ['实时连接', String(system.data.subscribers)],
      ]
    : [];

  return (
    <div className="panel">
      <header className="panel-head">
        <h2 className="panel-title">运行状态</h2>
      </header>
      {system.isPending ? (
        <div style={{ padding: 16, display: 'grid', gap: 12 }}>
          {[0, 1, 2, 3].map((i) => (
            <Skeleton className="skeleton-line" key={i} />
          ))}
        </div>
      ) : system.isError ? (
        <div style={{ padding: 16 }}>
          <Notice tone="danger">
            <div className="form-actions">
              <span>读取运行状态失败：{errText(system.error)}</span>
              <Button size="sm" onClick={() => void qc.invalidateQueries({ queryKey: ['system'] })}>
                重试
              </Button>
            </div>
          </Notice>
        </div>
      ) : (
        <dl className="kv">
          {rows.map(([label, value]) => (
            <div key={label} style={{ display: 'contents' }}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      <div className="form-grid">
        <div className="form-actions span-2">
          <Button
            onClick={() =>
              prune.mutate(undefined, {
                onSuccess: () => toast('已清理过期数据', 'ok'),
                onError: (error) => toast(errText(error), 'error'),
              })
            }
            busy={prune.isPending}
            busyLabel="清理中"
          >
            清理过期数据
          </Button>
          <span className="form-note">按数据保留设置删除过期记录</span>
        </div>
      </div>
    </div>
  );
}

export function Settings() {
  const [tab, setTab] = useState(tabFromHash);

  const onTabChange = (value: string) => {
    setTab(value);
    window.history.replaceState(null, '', `#${value}`);
  };

  return (
    <Tabs.Root value={tab} onValueChange={onTabChange}>
      <Tabs.List className="tabs-list" aria-label="设置分组">
        {TABS.map((item) => (
          <Tabs.Trigger key={item.value} className="tabs-trigger" value={item.value}>
            {item.label}
          </Tabs.Trigger>
        ))}
      </Tabs.List>
      <Tabs.Content className="tabs-content" value="general">
        <GeneralTab />
      </Tabs.Content>
      <Tabs.Content className="tabs-content" value="channels">
        <ChannelsTab />
      </Tabs.Content>
      <Tabs.Content className="tabs-content" value="security">
        <SecurityTab />
      </Tabs.Content>
      <Tabs.Content className="tabs-content" value="system">
        <SystemTab />
      </Tabs.Content>
    </Tabs.Root>
  );
}
