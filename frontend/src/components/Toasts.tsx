import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, Info, LockKeyhole, X } from 'lucide-react';
import { cx } from '../lib/cx';
import { useApp, type Toast } from '../state/store';

const TONE_ICON: Record<Exclude<Toast['tone'], 'success'>, typeof Info> = {
  info: Info,
  error: AlertTriangle,
  lock: LockKeyhole,
};

/** Success check that draws itself (circle closes, tick follows). */
function CheckDraw() {
  return (
    <svg className="check-draw" viewBox="0 0 24 24" aria-hidden="true">
      <circle cx="12" cy="12" r="9" />
      <path d="M8.2 12.4l2.6 2.6 5-5.4" />
    </svg>
  );
}

export function Toasts() {
  const { toasts, dismissToast } = useApp();
  // Exit phase: the store removes toasts instantly, so cache the last
  // toast objects and keep disappeared ones mounted ~200ms in their
  // toastOut state instead of teleporting away.
  const [leaving, setLeaving] = useState<ReadonlySet<number>>(new Set());
  const cacheRef = useRef<Map<number, Toast>>(new Map());
  const prevIdsRef = useRef<Set<number>>(new Set());

  useEffect(() => {
    toasts.forEach((t) => cacheRef.current.set(t.id, t));
  }, [toasts]);

  useEffect(() => {
    const current = new Set(toasts.map((t) => t.id));
    const gone = [...prevIdsRef.current].filter((id) => !current.has(id));
    prevIdsRef.current = current;
    if (!gone.length) return;
    setLeaving((prev) => new Set([...prev, ...gone]));
    const timer = window.setTimeout(() => {
      setLeaving((prev) => {
        const next = new Set(prev);
        gone.forEach((id) => next.delete(id));
        return next;
      });
      gone.forEach((id) => cacheRef.current.delete(id));
    }, 210);
    return () => window.clearTimeout(timer);
  }, [toasts]);

  const currentIds = new Set(toasts.map((t) => t.id));
  const rendered = [...cacheRef.current.values()].filter(
    (t) => currentIds.has(t.id) || leaving.has(t.id),
  );
  // Render-time cache may lag one commit behind the store on first mount;
  // fall back to the store list until the cache effect has run.
  const visible = rendered.length ? rendered : toasts;
  if (!visible.length) return null;

  return (
    <div className="toasts" aria-live="polite" aria-atomic="false">
      {visible.map((t) => {
        const Icon = t.tone === 'success' ? null : TONE_ICON[t.tone];
        return (
          <div
            key={t.id}
            className={cx('toast', `toast--${t.tone}`, leaving.has(t.id) && 'is-leaving')}
            role="status"
          >
            <span className="toast-icon">
              {Icon ? <Icon size={16} /> : <CheckDraw />}
            </span>
            <div className="toast-text">
              <strong className="toast-title">{t.title}</strong>
              {t.detail ? <span className="toast-detail">{t.detail}</span> : null}
            </div>
            <button
              type="button"
              className="toast-close"
              onClick={() => dismissToast(t.id)}
              aria-label="Dismiss notification"
              title="Dismiss"
            >
              <X size={13.5} />
            </button>
          </div>
        );
      })}
    </div>
  );
}
