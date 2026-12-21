import { useEffect, useRef, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { cx } from '../lib/cx';
import { useApp } from '../state/store';

const FOCUSABLE =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/**
 * Base glass dialog rendered in a portal. Closes on Escape / overlay click,
 * moves focus inside on mount and traps Tab while open.
 */
export function Modal({
  children,
  onClose,
  className,
  labelledBy,
  size = 'md',
  closeOnOverlay = true,
}: {
  children: ReactNode;
  onClose(): void;
  className?: string;
  labelledBy?: string;
  size?: 'sm' | 'md' | 'lg';
  closeOnOverlay?: boolean;
}) {
  const { modalExiting } = useApp();
  const ref = useRef<HTMLDivElement>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;

  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    const node = ref.current;
    const first = node?.querySelector<HTMLElement>('[data-autofocus]') ?? node;
    const timer = window.setTimeout(() => first?.focus({ preventScroll: true }), 30);

    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        closeRef.current();
        return;
      }
      if (e.key === 'Tab' && node) {
        const items = Array.from(node.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
          (el) => el.offsetParent !== null || el === document.activeElement,
        );
        if (!items.length) {
          e.preventDefault();
          node.focus();
          return;
        }
        const active = document.activeElement as HTMLElement | null;
        const idx = active ? items.indexOf(active) : -1;
        if (e.shiftKey) {
          if (idx <= 0) {
            e.preventDefault();
            items[items.length - 1].focus();
          }
        } else if (idx === items.length - 1 || idx === -1) {
          e.preventDefault();
          items[0].focus();
        }
      }
    };
    document.addEventListener('keydown', onKey);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener('keydown', onKey);
      if (previous && typeof previous.focus === 'function' && document.contains(previous)) {
        previous.focus({ preventScroll: true });
      }
    };
  }, []);

  return createPortal(
    <div
      className={cx('overlay', modalExiting && 'is-closing')}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && closeOnOverlay) onClose();
      }}
    >
      <div
        className={cx('modal', `modal--${size}`, modalExiting && 'is-closing', className)}
        role="dialog"
        aria-modal="true"
        aria-labelledby={labelledBy}
        tabIndex={-1}
        ref={ref}
      >
        {children}
      </div>
    </div>,
    document.body,
  );
}
