export type ToastKind = 'info' | 'ok' | 'error';

export interface ToastItem {
  id: number;
  message: string;
  kind: ToastKind;
}

/*
 * Toasts and open dialogs share one tiny store. A toast has to be rendered
 * inside the top-most open <dialog> to appear above its backdrop, so the
 * dialog stack lives next to the toast list.
 */

let items: ToastItem[] = [];
let version = 0;
let nextId = 1;
const listeners = new Set<() => void>();
const dialogs: HTMLDialogElement[] = [];
const slots: HTMLElement[] = [];

function emit(): void {
  version += 1;
  listeners.forEach((listener) => listener());
}

export function subscribeToasts(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function toastVersion(): number {
  return version;
}

export function toastItems(): ToastItem[] {
  return items;
}

export function toast(message: string, kind: ToastKind = 'info'): void {
  const id = nextId;
  nextId += 1;
  items = [...items, { id, message, kind }];
  emit();
  window.setTimeout(() => dismissToast(id), kind === 'error' ? 6000 : 3500);
}

export function dismissToast(id: number): void {
  if (!items.some((item) => item.id === id)) return;
  items = items.filter((item) => item.id !== id);
  emit();
}

/**
 * Registers an open dialog, its toast slot and locks the page behind it.
 * The slot is an element inside the dialog body, so a toast raised while the
 * dialog is open is laid out in the dialog itself and is never covered by
 * the backdrop.
 */
export function registerDialog(el: HTMLDialogElement, slot: HTMLElement): () => void {
  dialogs.push(el);
  slots.push(slot);
  document.body.classList.add('qs-scroll-locked');
  emit();
  return () => {
    const dialogIndex = dialogs.indexOf(el);
    if (dialogIndex >= 0) dialogs.splice(dialogIndex, 1);
    const slotIndex = slots.indexOf(slot);
    if (slotIndex >= 0) slots.splice(slotIndex, 1);
    if (dialogs.length === 0) document.body.classList.remove('qs-scroll-locked');
    emit();
  };
}

/** Where toasts are rendered: the top-most open dialog, else the page. */
export function toastContainer(): HTMLElement {
  return slots.length > 0 ? slots[slots.length - 1] : document.body;
}
