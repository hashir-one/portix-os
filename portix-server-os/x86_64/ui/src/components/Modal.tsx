import React, { useEffect, useId, useRef } from 'react';
import { X } from 'lucide-react';

const modalStack: symbol[] = [];

export function Modal({
  open,
  title,
  onClose,
  children,
  width = 'max-w-lg',
  closeDisabled = false,
  oskOffset = false,
}: {
  open: boolean;
  title: string;
  onClose: () => void;
  children: React.ReactNode;
  width?: string;
  closeDisabled?: boolean;
  oskOffset?: boolean;
}) {
  const titleId = useId();
  const cardRef = useRef<HTMLDivElement | null>(null);
  const backdropDownRef = useRef(false);
  const closeRef = useRef(onClose);
  const disabledRef = useRef(closeDisabled);
  closeRef.current = onClose;
  disabledRef.current = closeDisabled;

  useEffect(() => {
    if (!open) return;
    const token = Symbol('modal');
    modalStack.push(token);
    const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    // Focus first interactive element inside modal unless an input already autofocused it.
    const focusTimer = window.setTimeout(() => {
      const card = cardRef.current;
      if (!card || card.contains(document.activeElement)) return;
      const first = card.querySelector<HTMLElement>(
        'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
      );
      first?.focus();
    }, 10);

    const onKey = (e: KeyboardEvent) => {
      if (modalStack[modalStack.length - 1] !== token) return;
      if (e.key === 'Escape') {
        if (!disabledRef.current) closeRef.current();
        return;
      }
      if (e.key === 'Tab' && cardRef.current) {
        const items = Array.from(
          cardRef.current.querySelectorAll<HTMLElement>(
            'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])',
          ),
        );
        if (items.length === 0) return;
        const first = items[0];
        const last = items[items.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.clearTimeout(focusTimer);
      window.removeEventListener('keydown', onKey);
      const idx = modalStack.indexOf(token);
      if (idx >= 0) modalStack.splice(idx, 1);
      if (modalStack.length === 0) {
        document.body.style.overflow = prevOverflow;
      }
      prevFocus?.focus?.();
    };
  }, [open]);

  if (!open) return null;
  return (
    <div
      className={`anim-backdrop fixed inset-0 z-40 flex justify-center bg-black/60 p-3 sm:p-4 ${
        oskOffset ? 'items-start pb-56 pt-4' : 'items-center'
      }`}
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      onMouseDown={(e) => {
        backdropDownRef.current = e.target === e.currentTarget;
      }}
      onClick={(e) => {
        if (backdropDownRef.current && e.target === e.currentTarget && !closeDisabled) onClose();
        backdropDownRef.current = false;
      }}
    >
      <div
        ref={cardRef}
        className={`anim-modal card-flat flex ${oskOffset ? 'max-h-[calc(100vh-15rem)]' : 'max-h-[90vh]'} w-full ${width} flex-col shadow-xl`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex shrink-0 items-center justify-between border-b border-line px-4 py-2.5">
          <h3 id={titleId} className="truncate pr-2 text-sm font-semibold text-ink">{title}</h3>
          <button
            type="button"
            disabled={closeDisabled}
            onClick={onClose}
            className="flex h-8 w-8 shrink-0 items-center justify-center rounded text-muted hover:bg-elevated hover:text-ink disabled:opacity-40"
            aria-label="Close dialog"
          >
            <X className="size-4" />
          </button>
        </div>
        <div className="overflow-y-auto p-4">{children}</div>
      </div>
    </div>
  );
}
