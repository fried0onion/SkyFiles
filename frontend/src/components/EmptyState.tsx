import { useId, type ReactNode } from 'react';
import { cx } from '../lib/cx';

export type EmptyArtKind = 'clouds' | 'folder' | 'star' | 'clock' | 'mounts' | 'search';

function EmptyArt({ kind }: { kind: EmptyArtKind }) {
  const uid = useId().replace(/:/g, '');
  const u = (k: string) => `${uid}-${k}`;
  return (
    <svg width="224" height="142" viewBox="0 0 224 142" fill="none" aria-hidden="true" className="empty-art-svg">
      <defs>
        <linearGradient id={u('sky')} x1="30" y1="12" x2="190" y2="130" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#E0F2FE" />
          <stop offset="0.6" stopColor="#DBEAFE" />
          <stop offset="1" stopColor="#FFE8D2" />
        </linearGradient>
        <linearGradient id={u('blue')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#5BC5FF" />
          <stop offset="1" stopColor="#1D6FE8" />
        </linearGradient>
        <linearGradient id={u('white')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#FFFFFF" />
          <stop offset="1" stopColor="#E8F3FF" />
        </linearGradient>
        <linearGradient id={u('amber')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#FDBA74" />
          <stop offset="1" stopColor="#F59E0B" />
        </linearGradient>
        <linearGradient id={u('slate')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#64748B" />
          <stop offset="1" stopColor="#334155" />
        </linearGradient>
      </defs>
      <ellipse cx="112" cy="76" rx="96" ry="56" fill={`url(#${u('sky')})`} opacity="0.85" />
      <circle cx="42" cy="34" r="3" fill="#7DD3FC" opacity="0.8" />
      <circle cx="190" cy="40" r="2.2" fill="#FDBA74" opacity="0.9" />
      <circle cx="178" cy="112" r="3.2" fill="#93C5FD" opacity="0.7" />
      <path d="M28 108C52 98 76 114 100 104" stroke="#B6D5F5" strokeWidth="2" strokeLinecap="round" strokeDasharray="1 7" />

      {kind === 'clouds' ? (
        <>
          <circle cx="150" cy="42" r="21" fill="#FFE7C7" opacity="0.75" />
          <circle cx="150" cy="42" r="12" fill="#FFD29A" />
          <path d="M56 88c-11 0-18-8-16-18 2-10 12-16 22-12 3-16 22-24 36-15 10 6 14 16 12 25 11 2 17 12 14 21-2 7-9 11-17 11H62c-2 0-4-1-6-2z" fill={`url(#${u('white')})`} stroke="#FFFFFF" strokeWidth="2" />
          <path d="M118 102c-7 0-11-5-10-11 1-6 7-9 13-7 2-10 14-14 22-9 6 4 8 9 7 15 7 1 10 7 8 13-1 4-5 7-10 7h-30z" fill="#FFFFFF" fillOpacity="0.82" />
          <circle cx="168" cy="104" r="14" fill={`url(#${u('blue')})`} />
          <path d="M168 98v12M162 104h12" stroke="#FFFFFF" strokeWidth="2.6" strokeLinecap="round" />
        </>
      ) : null}

      {kind === 'folder' ? (
        <>
          <ellipse cx="112" cy="118" rx="58" ry="8" fill="#1D4ED8" opacity="0.1" />
          <rect x="82" y="34" width="62" height="46" rx="6" fill="#FFFFFF" transform="rotate(-6 113 57)" />
          <rect x="92" y="40" width="28" height="4" rx="2" fill="#CBD5E1" transform="rotate(-6 106 42)" />
          <path d="M60 58a8 8 0 0 1 8-8h26l9 10h53a8 8 0 0 1 8 8v50a8 8 0 0 1-8 8H68a8 8 0 0 1-8-8z" fill="#3B82F6" />
          <rect x="60" y="66" width="104" height="56" rx="9" fill={`url(#${u('blue')})`} />
          <rect x="61" y="67" width="102" height="54" rx="8" stroke="#FFFFFF" strokeOpacity="0.4" strokeWidth="1.6" />
          <path d="M72 78C92 74 132 74 152 78" stroke="#FFFFFF" strokeOpacity="0.35" strokeWidth="2.4" strokeLinecap="round" />
          <circle cx="172" cy="52" r="15" fill="#FFFFFF" />
          <circle cx="172" cy="52" r="12" fill={`url(#${u('blue')})`} />
          <path d="M172 46v12M166 52h12" stroke="#FFFFFF" strokeWidth="2.6" strokeLinecap="round" />
        </>
      ) : null}

      {kind === 'star' ? (
        <>
          <ellipse cx="112" cy="78" rx="58" ry="26" fill="none" stroke="#93C5FD" strokeWidth="1.6" strokeDasharray="3 6" transform="rotate(-16 112 78)" />
          <circle cx="112" cy="72" r="44" fill="#FFFFFF" opacity="0.75" />
          <path d="M112 36l11.4 23.2 25.6 3.7-18.5 18 4.4 25.5L112 94l-22.9 12.4 4.4-25.5-18.5-18 25.6-3.7z" fill={`url(#${u('amber')})`} stroke="#FFFFFF" strokeWidth="3" strokeLinejoin="round" />
          <circle cx="168" cy="42" r="10" fill="#7DD3FC" />
          <path d="M168 38v8M164 42h8" stroke="#FFFFFF" strokeWidth="2.2" strokeLinecap="round" />
          <circle cx="50" cy="98" r="4" fill="#FDBA74" />
        </>
      ) : null}

      {kind === 'clock' ? (
        <>
          <circle cx="112" cy="72" r="42" fill="#FFFFFF" />
          <circle cx="112" cy="72" r="36" fill="#F4F9FF" stroke={`url(#${u('blue')})`} strokeWidth="5" />
          <path d="M112 50v23l15 9" stroke="#1D4ED8" strokeWidth="4.6" strokeLinecap="round" strokeLinejoin="round" />
          <circle cx="112" cy="72" r="4.4" fill="#1D4ED8" />
          <circle cx="168" cy="46" r="11" fill="#FEF3C7" />
          <path d="M168 41v5l3 2" stroke="#D97706" strokeWidth="2.2" strokeLinecap="round" />
          <circle cx="52" cy="64" r="6" fill="#DBEAFE" />
          <circle cx="160" cy="108" r="4" fill="#FFD9B0" />
        </>
      ) : null}

      {kind === 'mounts' ? (
        <>
          <path d="M140 46c14 8 22 22 22 34" stroke="#93C5FD" strokeWidth="2" strokeDasharray="3 5" strokeLinecap="round" />
          <path d="M118 40c-8 0-14-6-12-13 1-7 9-11 16-8 2-11 16-16 25-10 7 4 10 11 8 17 8 1 12 8 10 15-1 5-6 8-12 8h-27c-3 0-6-1-8-3z" fill="#FFFFFF" />
          <circle cx="142" cy="24" r="5" fill="#FFD29A" />
          <rect x="50" y="76" width="112" height="42" rx="11" fill={`url(#${u('slate')})`} />
          <rect x="51" y="77" width="110" height="40" rx="10" stroke="#FFFFFF" strokeOpacity="0.22" strokeWidth="1.4" />
          <circle cx="68" cy="92" r="4" fill="#4ADE80" />
          <circle cx="82" cy="92" r="4" fill="#94A3B8" opacity="0.6" />
          <rect x="120" y="88" width="28" height="6" rx="3" fill="#0F172A" opacity="0.35" />
          <rect x="64" y="104" width="60" height="5" rx="2.5" fill="#FFFFFF" opacity="0.28" />
          <circle cx="168" cy="106" r="12" fill="#FFFFFF" />
          <path d="M162 106h12M168 100v12" stroke="#2563EB" strokeWidth="2.4" strokeLinecap="round" />
        </>
      ) : null}

      {kind === 'search' ? (
        <>
          <circle cx="102" cy="66" r="36" fill="#FFFFFF" stroke={`url(#${u('blue')})`} strokeWidth="7" />
          <circle cx="102" cy="66" r="28" fill="#F2F8FF" />
          <path d="M132 96l24 24" stroke={`url(#${u('blue')})`} strokeWidth="9" strokeLinecap="round" />
          <path d="M88 72c-5 0-8-4-7-8 1-4 5-7 10-5 1-7 10-10 15-6 5 3 6 8 5 11 5 1 7 5 6 9-1 3-4 5-7 5H91c-1 0-2 0-3-1z" fill="#7DD3FC" opacity="0.8" />
          <circle cx="168" cy="46" r="5" fill="#FDBA74" />
          <circle cx="52" cy="42" r="3.5" fill="#93C5FD" />
        </>
      ) : null}
    </svg>
  );
}

export function EmptyState({
  art,
  title,
  body,
  children,
  compact,
}: {
  art: EmptyArtKind;
  title: string;
  body?: ReactNode;
  children?: ReactNode;
  compact?: boolean;
}) {
  return (
    <div className={cx('empty', compact && 'empty--compact')}>
      <div className="empty-art">
        <EmptyArt kind={art} />
      </div>
      <h3 className="empty-title">{title}</h3>
      {body ? <p className="empty-body">{body}</p> : null}
      {children ? <div className="empty-actions">{children}</div> : null}
    </div>
  );
}
