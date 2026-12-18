import { useId } from 'react';

/** SkyFiles app mark: a white cloud with a warm sunrise tucked behind it. */
export function LogoMark({ size = 30 }: { size?: number }) {
  const id = useId().replace(/:/g, '');
  return (
    <svg
      className="logo-mark"
      width={size}
      height={size}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={`${id}-bg`} x1="6" y1="2" x2="58" y2="64" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#53C8FF" />
          <stop offset="0.5" stopColor="#1F8FF0" />
          <stop offset="1" stopColor="#1358D8" />
        </linearGradient>
        <linearGradient id={`${id}-cloud`} x1="14" y1="24" x2="48" y2="48" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#FFFFFF" />
          <stop offset="1" stopColor="#DFF1FF" />
        </linearGradient>
        <linearGradient id={`${id}-sheen`} x1="8" y1="2" x2="40" y2="40" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#FFFFFF" stopOpacity="0.42" />
          <stop offset="1" stopColor="#FFFFFF" stopOpacity="0" />
        </linearGradient>
      </defs>
      <rect width="64" height="64" rx="17" fill={`url(#${id}-bg)`} />
      <rect x="1" y="1" width="62" height="62" rx="16" stroke="#FFFFFF" strokeOpacity="0.28" strokeWidth="1.4" fill="none" />
      <circle cx="45.5" cy="19.5" r="9" fill="#FFD7A3" fillOpacity="0.35" />
      <circle cx="45.5" cy="19.5" r="5.4" fill="#FFE7C4" />
      <path
        d="M19.8 45.5a10.2 10.2 0 0 1 1.9-20.2 13.6 13.6 0 0 1 25.9 4.1 8.2 8.2 0 0 1 1.2 16.1z"
        fill={`url(#${id}-cloud)`}
      />
      <path
        d="M23 44.6c3.6-2.9 8.2-4.3 13.6-4.3 4.2 0 7.7.9 10.4 2.6"
        stroke="#8FD0FF"
        strokeOpacity="0.55"
        strokeWidth="2.2"
        strokeLinecap="round"
      />
      <path d="M0 0h64v30C44 18 20 16 0 30z" fill={`url(#${id}-sheen)`} />
    </svg>
  );
}

export function LogoLockup({ size = 30, subtitle }: { size?: number; subtitle?: boolean }) {
  return (
    <div className="logo-lockup">
      <LogoMark size={size} />
      <div className="logo-lockup-text">
        <span className="logo-word">SkyFiles</span>
        {subtitle ? <span className="logo-tagline">Every cloud, one sky.</span> : null}
      </div>
    </div>
  );
}
