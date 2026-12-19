import { useEffect, useRef, useState } from 'react';
import { errText } from '../lib/api';
import { toast } from '../lib/toast';
import { useSaveChannel } from '../lib/queries';
import type { Channel, ChannelInput, ChannelKind } from '../types';
import { Button, Dialog, SelectField, SwitchField, TextField } from './ui';

const KIND_OPTIONS = [
  { value: 'webhook', label: '通用 Webhook（JSON）' },
  { value: 'telegram', label: 'Telegram' },
  { value: 'feishu', label: '飞书' },
  { value: 'dingtalk', label: '钉钉' },
  { value: 'wecom', label: '企业微信' },
  { value: 'bark', label: 'Bark' },
  { value: 'gotify', label: 'Gotify' },
  { value: 'smtp', label: '邮件（SMTP）' },
  { value: 'wxpusher', label: 'WxPusher（微信推送）' },
];

const SEVERITY_OPTIONS = [
  { value: 'info', label: '全部（含恢复通知）' },
  { value: 'warning', label: '警告及以上' },
  { value: 'critical', label: '仅严重' },
];

interface KindConfig {
  endpoint: string;
  endpointHint?: string;
  endpointDefault: string;
  secret?: string;
  secretHint?: string;
  username?: string;
  target?: string;
}

const KIND_CONFIG: Record<ChannelKind, KindConfig> = {
  webhook: {
    endpoint: '推送地址',
    endpointHint: 'QuotaScan 会向这个地址 POST 一段 JSON',
    secret: '签名密钥',
    secretHint: '可选。填写后请求会带上 X-QuotaScan-Signature 头',
    endpointDefault: 'https://',
  },
  telegram: {
    endpoint: 'API 地址',
    endpointHint: '官方 API 填 https://api.telegram.org',
    secret: 'Bot Token',
    secretHint: '从 @BotFather 获取',
    target: 'Chat ID',
    endpointDefault: 'https://api.telegram.org',
  },
  feishu: {
    endpoint: '机器人 Webhook 地址',
    secret: '签名密钥',
    secretHint: '可选，机器人开启签名校验时填写',
    endpointDefault: 'https://open.feishu.cn/open-apis/bot/v2/hook/',
  },
  dingtalk: {
    endpoint: '机器人 Webhook 地址',
    secret: '加签密钥',
    secretHint: '可选，机器人开启加签时填写',
    endpointDefault: 'https://oapi.dingtalk.com/robot/send?access_token=',
  },
  wecom: {
    endpoint: '机器人 Webhook 地址',
    endpointDefault: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=',
  },
  bark: {
    endpoint: '推送地址',
    endpointHint: '例如 https://api.day.app/你的Key',
    endpointDefault: 'https://api.day.app/',
  },
  gotify: {
    endpoint: '服务器地址',
    endpointHint: '例如 https://gotify.example.com/message',
    secret: '应用 Token',
    secretHint: '在 Gotify 里创建应用后获得',
    endpointDefault: 'https://',
  },
  smtp: {
    endpoint: 'SMTP 服务器',
    endpointHint: 'host:port，465 端口走隐式 TLS，其他端口尝试 STARTTLS',
    secret: '密码或授权码',
    secretHint: '邮箱的登录密码或客户端授权码',
    username: '发件邮箱',
    target: '收件邮箱',
    endpointDefault: 'smtp.example.com:587',
  },
  wxpusher: {
    endpoint: 'API 地址',
    endpointHint: '留空使用官方地址 https://wxpusher.zjiecode.com',
    secret: 'AppToken 或 SPT',
    secretHint: '以 SPT_ 开头表示只发给自己，其他值按 AppToken 处理',
    target: '收件人',
    endpointDefault: '留空使用官方地址',
  },
};

interface ChannelDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  channel: Channel | null;
}

export function ChannelDialog({ open, onOpenChange, channel }: ChannelDialogProps) {
  const isEdit = channel !== null;
  const formRef = useRef<HTMLFormElement>(null);
  const [kind, setKind] = useState<ChannelKind>('webhook');
  const [enabled, setEnabled] = useState(true);
  const [minSeverity, setMinSeverity] = useState('info');
  const [inlineError, setInlineError] = useState('');
  const save = useSaveChannel();
  const cfg = KIND_CONFIG[kind];

  useEffect(() => {
    if (!open) return;
    setKind(channel?.kind ?? 'webhook');
    setEnabled(channel ? channel.enabled : true);
    setMinSeverity(channel?.min_severity ?? 'info');
    setInlineError('');
  }, [open, channel]);

  const endpointHint = isEdit
    ? `已保存 ${channel.secret_hint || '（地址中含密钥）'}，留空表示不修改`
    : cfg.endpointHint;

  const submit = () => {
    const form = formRef.current;
    if (!form) return;
    if (!form.reportValidity()) return;
    const data = new FormData(form);
    const text = (name: string) => String(data.get(name) ?? '').trim();
    const body: ChannelInput = {
      name: text('name'),
      kind,
      enabled,
      endpoint: text('endpoint'),
      username: text('username'),
      target: text('target'),
      secret: text('secret'),
      clear_secret: false,
      min_severity: minSeverity,
    };
    setInlineError('');
    save.mutate(
      { id: channel?.id ?? null, input: body },
      {
        onSuccess: () => {
          toast(isEdit ? '渠道已保存' : '渠道已添加', 'ok');
          onOpenChange(false);
        },
        onError: (error) => setInlineError(errText(error)),
      },
    );
  };

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? '编辑通知渠道' : '添加通知渠道'}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)} disabled={save.isPending}>
            取消
          </Button>
          <Button variant="primary" onClick={submit} busy={save.isPending} busyLabel={isEdit ? '保存' : '添加'}>
            {isEdit ? '保存' : '添加'}
          </Button>
        </>
      }
    >
      <form
        ref={formRef}
        className="form-grid"
        autoComplete="off"
        key={`${channel?.id ?? 'new'}-${open}`}
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        <TextField
          label="渠道名称"
          name="name"
          required
          maxLength={60}
          defaultValue={channel?.name ?? ''}
          placeholder="例如 我的 Webhook"
          data-autofocus
        />
        <SelectField
          label="类型"
          name="kind"
          options={KIND_OPTIONS}
          value={kind}
          onChange={(event) => setKind(event.target.value as ChannelKind)}
        />
        <TextField
          label={cfg.endpoint}
          name="endpoint"
          required={!isEdit && kind !== 'wxpusher'}
          placeholder={isEdit ? `已保存 ${channel.secret_hint || '（地址中含密钥）'}，留空表示不修改` : cfg.endpointDefault}
          hint={endpointHint}
          wide
        />
        {cfg.secret ? (
          <TextField
            label={cfg.secret}
            name="secret"
            type="password"
            autoComplete="new-password"
            placeholder={isEdit && channel.has_secret ? '留空表示不修改' : ''}
            hint={cfg.secretHint}
          />
        ) : null}
        {cfg.username ? (
          <TextField
            label={cfg.username}
            name="username"
            type="email"
            autoComplete="off"
            defaultValue={channel?.username ?? ''}
            placeholder="noreply@example.com"
            hint="它同时作为 SMTP 登录账号"
            required
          />
        ) : null}
        {cfg.target ? (
          <TextField
            label={cfg.target}
            name="target"
            defaultValue={channel?.target ?? ''}
            hint={
              kind === 'smtp'
                ? '多个收件邮箱用逗号分隔'
                : kind === 'wxpusher'
                  ? 'AppToken 模式填 UID_… 或 Topic ID，多个用逗号分隔；SPT 模式可留空'
                  : undefined
            }
            required={kind !== 'wxpusher'}
          />
        ) : null}
        <SelectField
          label="最低级别"
          name="min_severity"
          options={SEVERITY_OPTIONS}
          value={minSeverity}
          onChange={(event) => setMinSeverity(event.target.value)}
          hint="低于这个级别的通知不会发送"
        />
        <SwitchField label="启用" checked={enabled} onCheckedChange={setEnabled} />
        {inlineError ? (
          <span className="field-error span-2" role="alert">
            {inlineError}
          </span>
        ) : null}
      </form>
    </Dialog>
  );
}
