import { AlertTriangle, CheckCircle2, Info, LockKeyhole, X } from 'lucide-react';
import { cx } from '../lib/cx';
import { useApp, type Toast } from '../state/store';

const TONE_ICON: Record<Toast['tone'], typeof Info> = {
  success: CheckCircle2,
  info: Info,
  error: AlertTriangle,
  lock: LockKeyhole,
};

export function Toasts() {
  const { toasts, dismissToast } = useApp();
  if (!toasts.length) return null;
  return (
    <div className="toasts" aria-live="polite" aria-atomic="false">
      {toasts.map((t) => {
        const Icon = TONE_ICON[t.tone];
        return (
          <div key={t.id} className={cx('toast', `toast--${t.tone}`)} role="status">
            <span className="toast-icon">
              <Icon size={16} />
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
