import { useEffect, useRef, useState } from 'react';
import { errText } from '../lib/api';
import { toast } from '../lib/toast';
import { useDeleteAccount, useSaveAccount } from '../lib/queries';
import type { AccountInput, AccountView, Provider } from '../types';
import { Button, ConfirmDialog, Dialog, SelectField, SwitchField, TextField, TextareaField } from './ui';

const PROVIDER_OPTIONS = [
  { value: 'newapi', label: 'New API' },
  { value: 'sub2api', label: 'Sub2API' },
];

const AUTH_OPTIONS = [
  { value: 'auto', label: '自动（先 Bearer，失败再试裸令牌）' },
  { value: 'bearer', label: 'Bearer 令牌' },
  { value: 'raw', label: '裸令牌' },
];

const FX_OPTIONS = [
  { value: 'site', label: '优先用站点提供的汇率' },
  { value: 'custom', label: '自定义汇率' },
  { value: 'default', label: '总是用全局默认汇率' },
];

function numOrNull(value: string): number | null {
  const trimmed = value.trim();
  if (trimmed === '') return null;
  const n = Number(trimmed);
  return Number.isFinite(n) ? n : null;
}

interface AccountDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** null creates a new account. */
  account: AccountView | null;
  /** Called after the account was deleted, so the page can navigate away. */
  onDeleted?: (id: number) => void;
}

export function AccountDialog({ open, onOpenChange, account, onDeleted }: AccountDialogProps) {
  const isEdit = account !== null;
  const formRef = useRef<HTMLFormElement>(null);
  const [provider, setProvider] = useState<Provider>('newapi');
  const [authMode, setAuthMode] = useState('auto');
  const [fxMode, setFxMode] = useState('site');
  const [enabled, setEnabled] = useState(true);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [inlineError, setInlineError] = useState('');
  const save = useSaveAccount();
  const remove = useDeleteAccount();

  // Reset the controlled fields whenever the dialog is opened.
  useEffect(() => {
    if (!open) return;
    setProvider(account?.provider ?? 'newapi');
    setAuthMode(account?.auth_mode ?? 'auto');
    setFxMode(account?.fx_mode ?? 'site');
    setEnabled(account ? account.enabled : true);
    setConfirmDelete(false);
    setInlineError('');
  }, [open, account]);

  const secretHint = isEdit && account.has_secret
    ? `已保存 ${account.secret_hint}，留空表示不修改`
    : provider === 'newapi'
      ? '访问令牌，nap_ 开头的新版令牌或旧版系统访问令牌'
      : 'API Key，sk- 开头。建议用不带额度限制的 Key';

  const panelHint = isEdit && account.has_login_password
    ? `已保存 ${account.login_password_hint}，留空表示不修改`
    : '可选，与面板邮箱一起使用';

  const submit = () => {
    const form = formRef.current;
    if (!form) return;
    // The dialog buttons are not submit buttons, so run the browser's own
    // validation by hand before sending anything.
    if (!form.reportValidity()) return;
    const data = new FormData(form);
    const text = (name: string) => String(data.get(name) ?? '').trim();
    const body: AccountInput = {
      name: text('name'),
      provider,
      base_url: text('base_url'),
      secret: text('secret'),
      clear_secret: false,
      login_email: text('login_email'),
      login_password: text('login_password'),
      auth_mode: provider === 'newapi' ? authMode : 'auto',
      interval_sec: Number(text('interval_sec') || 0),
      enabled,
      fx_mode: fxMode,
      fx_rate: fxMode === 'custom' ? numOrNull(text('fx_rate')) : null,
      low_balance: numOrNull(text('low_balance')),
      notes: text('notes'),
    };
    if (!isEdit && !body.secret && !body.login_password) {
      setInlineError('请填写凭据：新账号至少需要访问令牌或面板密码');
      return;
    }
    setInlineError('');
    save.mutate(
      { id: account?.id ?? null, input: body },
      {
        onSuccess: () => {
          toast(isEdit ? '账号已保存' : '账号已添加，正在抓取', 'ok');
          onOpenChange(false);
        },
        onError: (error) => setInlineError(errText(error)),
      },
    );
  };

  const confirmRemove = () => {
    if (!account) return;
    remove.mutate(account.id, {
      onSuccess: () => {
        setConfirmDelete(false);
        toast('账号已删除', 'ok');
        onOpenChange(false);
        onDeleted?.(account.id);
      },
      onError: (error) => toast(errText(error), 'error'),
    });
  };

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={onOpenChange}
        title={isEdit ? '编辑账号' : '添加账号'}
        footer={
          <>
            {isEdit ? (
              <Button
                variant="danger"
                className="dialog-foot-left"
                onClick={() => setConfirmDelete(true)}
                disabled={save.isPending}
              >
                删除
              </Button>
            ) : null}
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
          // Remounting on open resets every uncontrolled default value.
          key={`${account?.id ?? 'new'}-${open}`}
          ref={formRef}
          className="form-grid"
          autoComplete="off"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <TextField
            label="账号名称"
            name="name"
            required
            maxLength={60}
            defaultValue={account?.name ?? ''}
            placeholder="例如 example 主号"
            data-autofocus
          />
          <SelectField
            label="站点类型"
            name="provider"
            options={PROVIDER_OPTIONS}
            value={provider}
            onChange={(event) => setProvider(event.target.value as Provider)}
          />
          <TextField
            label="站点地址"
            name="base_url"
            required
            type="text"
            inputMode="url"
            autoComplete="url"
            defaultValue={account?.base_url ?? ''}
            placeholder="https://example.com"
            hint="New API 填面板地址；Sub2API 可以填到 /v1"
            wide
          />
          <TextField
            label="凭据"
            name="secret"
            type="password"
            autoComplete="new-password"
            hint={secretHint}
          />
          {provider === 'newapi' ? (
            <SelectField
              label="鉴权方式"
              name="auth_mode"
              options={AUTH_OPTIONS}
              value={authMode}
              onChange={(event) => setAuthMode(event.target.value)}
              hint="仅 New API 需要，旧版站点通常用自动"
            />
          ) : null}
          {provider === 'sub2api' ? (
            <>
              <TextField
                label="面板邮箱"
                name="login_email"
                type="email"
                autoComplete="off"
                defaultValue={account?.login_email ?? ''}
                placeholder="面板登录邮箱"
                hint="可选，仅在 API Key 读不到账户余额时使用"
              />
              <TextField
                label="面板密码"
                name="login_password"
                type="password"
                autoComplete="new-password"
                hint={panelHint}
              />
            </>
          ) : null}
          <TextField
            label="轮询间隔（秒）"
            name="interval_sec"
            type="number"
            step={1}
            min={0}
            max={86400}
            defaultValue={account?.interval_sec ? String(account.interval_sec) : ''}
            placeholder="0 表示用全局默认"
          />
          <TextField
            label="低余额阈值（美元）"
            name="low_balance"
            type="number"
            step="0.01"
            min={0}
            defaultValue={account?.low_balance !== null && account?.low_balance !== undefined ? String(account.low_balance) : ''}
            placeholder="留空用全局阈值"
          />
          <SelectField
            label="汇率模式"
            name="fx_mode"
            options={FX_OPTIONS}
            value={fxMode}
            onChange={(event) => setFxMode(event.target.value)}
          />
          {fxMode === 'custom' ? (
            <TextField
              label="1 美元 = ? 人民币"
              name="fx_rate"
              type="number"
              step="0.0001"
              min="0.0001"
              max={1000}
              required
              defaultValue={account?.fx_rate !== null && account?.fx_rate !== undefined ? String(account.fx_rate) : ''}
              placeholder="例如 7.20"
            />
          ) : null}
          <TextareaField
            label="备注"
            name="notes"
            rows={2}
            maxLength={500}
            defaultValue={account?.notes ?? ''}
            wide
          />
          <SwitchField label="启用定时抓取" checked={enabled} onCheckedChange={setEnabled} />
          {inlineError ? (
            <div className="field field-wide">
              <span className="field-error" role="alert">
                {inlineError}
              </span>
            </div>
          ) : null}
        </form>
      </Dialog>
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title="删除账号"
        text={account ? `删除「${account.name}」及其全部历史记录？这个操作无法撤销。` : ''}
        confirmText="删除"
        danger
        busy={remove.isPending}
        onConfirm={confirmRemove}
      />
    </>
  );
}
