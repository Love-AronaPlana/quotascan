import {
  forwardRef,
  useEffect,
  useId,
  useRef,
  useSyncExternalStore,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react';
import { createPortal } from 'react-dom';
import * as Switch from '@radix-ui/react-switch';
import { CircleAlert, CircleCheck, Info, Loader2, X } from 'lucide-react';
import {
  dismissToast,
  registerDialog,
  subscribeToasts,
  toastContainer,
  toastItems,
  toastVersion,
  type ToastKind,
} from '../lib/toast';
import type { AccountView } from '../types';

export function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ');
}

/* ------------------------------------------------------------------ button */

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger';
  size?: 'sm' | 'md';
  /** Shows a spinner and blocks activation without taking focus away. */
  busy?: boolean;
  busyLabel?: string;
  block?: boolean;
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'secondary', size = 'md', busy = false, busyLabel, block, className, children, onClick, type = 'button', disabled, ...rest },
  ref,
) {
  const blocked = busy || disabled === true;
  return (
    <button
      ref={ref}
      type={type}
      className={cx('btn', `btn-${variant}`, size === 'sm' && 'btn-sm', block && 'btn-block', className)}
      disabled={disabled}
      aria-disabled={blocked || undefined}
      aria-busy={busy || undefined}
      onClick={(event) => {
        if (blocked) {
          event.preventDefault();
          return;
        }
        onClick?.(event);
      }}
      {...rest}
    >
      {busy ? (
        <>
          <Loader2 className="spin" size={16} aria-hidden="true" />
          {busyLabel ?? children}
        </>
      ) : (
        children
      )}
    </button>
  );
});

interface IconButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  label: string;
}

export const IconButton = forwardRef<HTMLButtonElement, IconButtonProps>(function IconButton(
  { label, className, children, type = 'button', ...rest },
  ref,
) {
  return (
    <button ref={ref} type={type} className={cx('icon-btn', className)} aria-label={label} title={label} {...rest}>
      {children}
    </button>
  );
});

/* ------------------------------------------------------------------- forms */

interface FieldBase {
  label: string;
  hint?: string;
  error?: string;
  wide?: boolean;
}

function describedBy(id: string, hint?: string, error?: string): string | undefined {
  const ids = [hint ? `${id}-hint` : '', error ? `${id}-error` : ''].filter(Boolean);
  return ids.length > 0 ? ids.join(' ') : undefined;
}

function FieldFrame({
  id,
  label,
  hint,
  error,
  wide,
  children,
}: FieldBase & { id: string; children: ReactNode }) {
  return (
    <div className={cx('field', wide && 'field-wide')}>
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      {children}
      {hint ? (
        <span className="field-hint" id={`${id}-hint`}>
          {hint}
        </span>
      ) : null}
      {error ? (
        <span className="field-error" id={`${id}-error`}>
          {error}
        </span>
      ) : null}
    </div>
  );
}

type TextFieldProps = FieldBase & InputHTMLAttributes<HTMLInputElement>;

/** A labelled input whose hint and error are linked with aria-describedby. */
export function TextField({ label, hint, error, wide, id, className, ...rest }: TextFieldProps) {
  const generated = useId();
  const fieldId = id ?? generated;
  return (
    <FieldFrame id={fieldId} label={label} hint={hint} error={error} wide={wide}>
      <input
        id={fieldId}
        className={cx('input', className)}
        aria-describedby={describedBy(fieldId, hint, error)}
        aria-invalid={error ? true : undefined}
        {...rest}
      />
    </FieldFrame>
  );
}

interface Option {
  value: string;
  label: string;
}

type SelectFieldProps = FieldBase & SelectHTMLAttributes<HTMLSelectElement> & { options: Option[] };

export function SelectField({ label, hint, error, wide, id, className, options, ...rest }: SelectFieldProps) {
  const generated = useId();
  const fieldId = id ?? generated;
  return (
    <FieldFrame id={fieldId} label={label} hint={hint} error={error} wide={wide}>
      <select
        id={fieldId}
        className={cx('input', className)}
        aria-describedby={describedBy(fieldId, hint, error)}
        {...rest}
      >
        {options.map((option) => (
          <option key={option.value} value={option.value}>
            {option.label}
          </option>
        ))}
      </select>
    </FieldFrame>
  );
}

type TextareaFieldProps = FieldBase & TextareaHTMLAttributes<HTMLTextAreaElement>;

export function TextareaField({ label, hint, error, wide, id, className, ...rest }: TextareaFieldProps) {
  const generated = useId();
  const fieldId = id ?? generated;
  return (
    <FieldFrame id={fieldId} label={label} hint={hint} error={error} wide={wide}>
      <textarea
        id={fieldId}
        className={cx('input', className)}
        aria-describedby={describedBy(fieldId, hint, error)}
        {...rest}
      />
    </FieldFrame>
  );
}

interface SwitchFieldProps {
  label: string;
  hint?: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
}

export function SwitchField({ label, hint, checked, onCheckedChange, disabled }: SwitchFieldProps) {
  const id = useId();
  return (
    <div className="field field-wide">
      <div className="switch-row">
        <Switch.Root
          id={id}
          className="switch-root"
          checked={checked}
          onCheckedChange={onCheckedChange}
          disabled={disabled}
          aria-describedby={hint ? `${id}-hint` : undefined}
        >
          <Switch.Thumb className="switch-thumb" />
        </Switch.Root>
        <label className="field-label" htmlFor={id}>
          {label}
        </label>
      </div>
      {hint ? (
        <span className="field-hint" id={`${id}-hint`}>
          {hint}
        </span>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------ small pieces */

export function Pill({ tone, children }: { tone: 'ok' | 'warn' | 'danger' | 'muted' | 'type'; children: ReactNode }) {
  return <span className={`pill pill-${tone}`}>{children}</span>;
}

export function StatusPill({ account }: { account: AccountView }) {
  if (!account.enabled) return <Pill tone="muted">已停用</Pill>;
  if (!account.has_secret && !account.has_login_password) return <Pill tone="warn">缺少凭据</Pill>;
  if (!account.snapshot_at) return <Pill tone="muted">等待首次抓取</Pill>;
  if (!account.snapshot_ok) return <Pill tone="danger">抓取失败</Pill>;
  if (account.kind === 'key_quota') return <Pill tone="warn">仅 Key 配额</Pill>;
  if (account.kind === 'subscription') return <Pill tone="type">订阅额度</Pill>;
  if (account.kind === 'tokens') return <Pill tone="type">代币额度</Pill>;
  return <Pill tone="ok">正常</Pill>;
}

export function Skeleton({ className }: { className?: string }) {
  return <div className={cx('skeleton', className)} aria-hidden="true" />;
}

export function EmptyState({
  icon,
  title,
  text,
  action,
  small,
}: {
  icon?: ReactNode;
  title?: string;
  text: string;
  action?: ReactNode;
  small?: boolean;
}) {
  return (
    <div className={cx('empty', small && 'empty-sm')}>
      {icon ? (
        <div className="empty-icon" aria-hidden="true">
          {icon}
        </div>
      ) : null}
      {title ? <h2 className="empty-title">{title}</h2> : null}
      <p className="empty-text">{text}</p>
      {action}
    </div>
  );
}

export function Notice({ tone, children }: { tone: 'danger' | 'info'; children: ReactNode }) {
  return (
    <div className={`notice notice-${tone}`} role={tone === 'danger' ? 'alert' : 'status'}>
      {children}
    </div>
  );
}

interface SegmentedProps<T extends string> {
  label: string;
  options: Array<{ value: T; label: string }>;
  value: T;
  onChange: (value: T) => void;
}

/**
 * A group of toggle buttons. It is a `group`, not a `tablist`, because the
 * buttons filter content instead of switching panels. Left and right arrows
 * move the focus between the buttons.
 */
export function Segmented<T extends string>({ label, options, value, onChange }: SegmentedProps<T>) {
  const ref = useRef<HTMLDivElement>(null);
  const onKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
    const buttons = Array.from(ref.current?.querySelectorAll('button') ?? []);
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
    if (index < 0) return;
    event.preventDefault();
    const next = event.key === 'ArrowLeft' ? index - 1 : index + 1;
    buttons[(next + buttons.length) % buttons.length]?.focus();
  };
  return (
    <div className="segmented" role="group" aria-label={label} ref={ref} onKeyDown={onKeyDown}>
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          className="seg"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

/* ------------------------------------------------------------------ dialog */

interface DialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  children: ReactNode;
  footer?: ReactNode;
}

/**
 * The native <dialog> element. showModal() puts it in the top layer, which
 * gives focus trapping, Esc, an inert background and focus restoration
 * without any script-injected stylesheet.
 */
export function Dialog({ open, onOpenChange, title, description, children, footer }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null);
  const slotRef = useRef<HTMLDivElement>(null);
  const openedAt = useRef(0);
  const pressOnBackdrop = useRef(false);
  const titleId = useId();
  const descId = useId();
  // The native close event is handled with a plain listener instead of the
  // onClose prop: the effect cleanup closes the dialog too, and the event it
  // queues must not be mistaken for the user pressing Esc.
  const onOpenChangeRef = useRef(onOpenChange);
  useEffect(() => {
    onOpenChangeRef.current = onOpenChange;
  });

  useEffect(() => {
    const el = ref.current;
    if (!el || !open) return;
    if (!el.open) {
      if (typeof el.showModal === 'function') el.showModal();
      else el.setAttribute('open', '');
      openedAt.current = Date.now();
    }
    const handleClose = () => {
      // Closed by Esc or by the close button. A close queued by an earlier
      // cleanup finds the dialog open again and is ignored.
      if (el.open) return;
      onOpenChangeRef.current(false);
    };
    el.addEventListener('close', handleClose);
    const unregister = registerDialog(el, slotRef.current ?? el);
    // Focus the field the form marks as the first one, instead of the
    // close button the browser would pick.
    const first = el.querySelector<HTMLElement>('[data-autofocus]');
    first?.focus();
    return () => {
      el.removeEventListener('close', handleClose);
      unregister();
      if (el.open) el.close();
    };
  }, [open]);

  return (
    <dialog
      ref={ref}
      className="qs-dialog"
      aria-labelledby={titleId}
      aria-describedby={description ? descId : undefined}
      onPointerDown={(event) => {
        pressOnBackdrop.current = event.target === ref.current;
      }}
      onClick={(event) => {
        // Closing on the backdrop must be deliberate: the press has to start
        // on it, and it must not land right after opening, or a double click
        // on the opener would close the dialog immediately.
        const deliberate =
          pressOnBackdrop.current && event.target === ref.current && Date.now() - openedAt.current > 350;
        pressOnBackdrop.current = false;
        if (deliberate) onOpenChange(false);
      }}
    >
      <div className="dialog-head">
        <h2 className="dialog-title" id={titleId}>
          {title}
        </h2>
        <IconButton label="关闭" onClick={() => onOpenChange(false)}>
          <X size={16} aria-hidden="true" />
        </IconButton>
      </div>
      <div className="dialog-body">
        {description ? (
          <p id={descId} className="field-hint">
            {description}
          </p>
        ) : null}
        {children}
        <div className="dialog-toasts" ref={slotRef} />
      </div>
      {footer ? <div className="dialog-foot">{footer}</div> : null}
    </dialog>
  );
}

interface ConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  text: string;
  confirmText?: string;
  danger?: boolean;
  busy?: boolean;
  onConfirm: () => void;
}

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  text,
  confirmText = '确定',
  danger = false,
  busy = false,
  onConfirm,
}: ConfirmDialogProps) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      description={text}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)} disabled={busy}>
            取消
          </Button>
          <Button variant={danger ? 'danger' : 'primary'} onClick={onConfirm} busy={busy} busyLabel={confirmText}>
            {confirmText}
          </Button>
        </>
      }
    >
      {null}
    </Dialog>
  );
}

/* ------------------------------------------------------------------- toast */

const TOAST_ICON: Record<ToastKind, typeof Info> = {
  info: Info,
  ok: CircleCheck,
  error: CircleAlert,
};

/**
 * Renders the toast list in the top-most open dialog, or on the page when no
 * dialog is open, so a message raised from a dialog is never hidden behind
 * its backdrop.
 */
export function Toaster() {
  useSyncExternalStore(subscribeToasts, toastVersion, toastVersion);
  const items = toastItems();
  const container = toastContainer();
  return createPortal(
    <ol className="toast-viewport" role="region" aria-label="通知" aria-live="polite">
      {items.map((item) => {
        const Icon = TOAST_ICON[item.kind];
        return (
          <li key={item.id} className={`toast toast-${item.kind}`} role={item.kind === 'error' ? 'alert' : 'status'}>
            <Icon className="toast-icon" size={16} aria-hidden="true" />
            <span className="toast-text">{item.message}</span>
            <button type="button" className="toast-close" aria-label="关闭通知" onClick={() => dismissToast(item.id)}>
              <X size={14} aria-hidden="true" />
            </button>
          </li>
        );
      })}
    </ol>,
    container,
  );
}
