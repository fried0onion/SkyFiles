import { useId } from 'react';

interface Props {
  provider: string;
  size?: number;
  className?: string;
}

/**
 * Brand-coloured provider glyphs drawn locally as inline SVG (no CDN assets,
 * no third-party trademark files). Used for account rows, cards, list rows and
 * the Add Cloud wizard.
 */
export function ProviderGlyph({ provider, size = 18, className }: Props) {
  const id = useId().replace(/:/g, '');
  const common = {
    width: size,
    height: size,
    viewBox: '0 0 24 24',
    fill: 'none',
    className: className ? `provider-glyph ${className}` : 'provider-glyph',
    'aria-hidden': true as const,
  };

  switch (provider) {
    case 'gdrive':
      return (
        <svg {...common}>
          <path d="M12 2.6 22.3 20.1 17.7 18.7 12 9.3z" fill="#00AC47" />
          <path d="M12 2.6 1.7 20.1 6.3 18.7 12 9.3z" fill="#FFBA00" />
          <path d="M1.9 20.1h20.2l-2.3-1.6H6.3z" fill="#2684FC" transform="translate(0 0.1)" />
          <path d="M6.3 18.7h11.4L15.3 15H8.7z" fill="none" />
        </svg>
      );
    case 'dropbox':
      return (
        <svg {...common}>
          <path d="M7 2.6 1.9 5.9 7 9.2l5.1-3.3z" fill="#0061FF" />
          <path d="M17 2.6 11.9 5.9 17 9.2l5.1-3.3z" fill="#0061FF" />
          <path d="M7 8.9 1.9 12.2 7 15.5l5.1-3.3z" fill="#3D8BFF" />
          <path d="M17 8.9 11.9 12.2 17 15.5l5.1-3.3z" fill="#3D8BFF" />
          <path d="M12 14.4 7.4 17.4 12 20.4l4.6-3z" fill="#0061FF" />
        </svg>
      );
    case 'onedrive':
      return (
        <svg {...common}>
          <defs>
            <linearGradient id={`${id}-od`} x1="3" y1="5" x2="21" y2="20" gradientUnits="userSpaceOnUse">
              <stop offset="0" stopColor="#38A6FF" />
              <stop offset="1" stopColor="#0B5FCC" />
            </linearGradient>
          </defs>
          <path
            d="M8.6 19.4h9.6a4 4 0 0 0 .6-7.95 6.3 6.3 0 0 0-11.9-2.1A5.2 5.2 0 0 0 8.6 19.4z"
            fill={`url(#${id}-od)`}
          />
          <path
            d="M8.3 19.4h6.1a3.5 3.5 0 0 0 .3-6.98 5 5 0 0 0-9.4-.9 4.2 4.2 0 0 0 3 7.88z"
            fill="#0A4CA8"
            fillOpacity="0.55"
          />
        </svg>
      );
    case 's3':
      return (
        <svg {...common}>
          <defs>
            <linearGradient id={`${id}-s3`} x1="5" y1="6" x2="19" y2="21" gradientUnits="userSpaceOnUse">
              <stop offset="0" stopColor="#FFA43D" />
              <stop offset="1" stopColor="#E2660A" />
            </linearGradient>
          </defs>
          <path
            d="M5.4 7.4h13.2l-1.3 11.5a2 2 0 0 1-2 1.8H8.7a2 2 0 0 1-2-1.8z"
            fill={`url(#${id}-s3)`}
          />
          <ellipse cx="12" cy="7.2" rx="6.6" ry="2.6" fill="#FFD08F" />
          <ellipse cx="12" cy="7.2" rx="4.4" ry="1.5" fill="#F28A1F" />
          <path d="M8.9 11.4h6.2M8.4 14.8h7.2" stroke="#FFE0B8" strokeWidth="1.5" strokeLinecap="round" strokeOpacity="0.85" />
        </svg>
      );
    case 'webdav':
      return (
        <svg {...common}>
          <circle cx="12" cy="12" r="9.2" stroke="#0D9488" strokeWidth="1.9" />
          <ellipse cx="12" cy="12" rx="4.1" ry="9.2" stroke="#0D9488" strokeWidth="1.7" />
          <path d="M3.4 9.2h17.2M3.4 14.8h17.2" stroke="#0D9488" strokeWidth="1.7" strokeLinecap="round" />
          <circle cx="17.8" cy="6.4" r="2.6" fill="#5EEAD4" stroke="#FFFFFF" strokeWidth="1.2" />
        </svg>
      );
    case 'local':
      return (
        <svg {...common}>
          <defs>
            <linearGradient id={`${id}-loc`} x1="3" y1="5" x2="20" y2="20" gradientUnits="userSpaceOnUse">
              <stop offset="0" stopColor="#7FB8FF" />
              <stop offset="1" stopColor="#3576E8" />
            </linearGradient>
          </defs>
          <path d="M2.6 7.2a2 2 0 0 1 2-2h4.6l2 2.2h8.2a2 2 0 0 1 2 2v8.2a2 2 0 0 1-2 2H4.6a2 2 0 0 1-2-2z" fill="#2C63C9" />
          <path d="M2.6 10h18.8v7.6a2 2 0 0 1-2 2H4.6a2 2 0 0 1-2-2z" fill={`url(#${id}-loc)`} />
          <path d="M5.2 11.6h13.6" stroke="#FFFFFF" strokeOpacity="0.45" strokeWidth="1.1" strokeLinecap="round" />
        </svg>
      );
    case 'demo':
    default:
      return (
        <svg {...common}>
          <defs>
            <linearGradient id={`${id}-demo`} x1="3" y1="3" x2="21" y2="21" gradientUnits="userSpaceOnUse">
              <stop offset="0" stopColor="#38BDF8" />
              <stop offset="1" stopColor="#0369A1" />
            </linearGradient>
          </defs>
          <path
            d="M12 2.4c.7 4.9 2.6 7 7.6 7.8-5 .8-6.9 2.9-7.6 7.8-.7-4.9-2.6-7-7.6-7.8 5-.8 6.9-2.9 7.6-7.8z"
            fill={`url(#${id}-demo)`}
          />
          <path d="M18.4 14.2c.35 2.3 1.3 3.3 3.6 3.7-2.3.4-3.25 1.4-3.6 3.7-.35-2.3-1.3-3.3-3.6-3.7 2.3-.4 3.25-1.4 3.6-3.7z" fill="#7DD3FC" />
          <circle cx="5" cy="18.6" r="1.7" fill="#BAE6FD" />
        </svg>
      );
  }
}

/** Human label for provider ids, including ones unknown to the mock. */
export function providerLabel(provider: string): string {
  switch (provider) {
    case 'gdrive':
      return 'Google Drive';
    case 'dropbox':
      return 'Dropbox';
    case 'onedrive':
      return 'OneDrive';
    case 's3':
      return 'Amazon S3';
    case 'webdav':
      return 'WebDAV';
    case 'local':
      return 'Local folder';
    case 'demo':
      return 'Demo cloud';
    default:
      return provider;
  }
}

/** Soft tinted tile behind a provider glyph. */
export function ProviderTile({ provider, color, size = 36 }: { provider: string; color?: string; size?: number }) {
  const tint = color ?? '#0EA5E9';
  return (
    <span
      className="provider-tile"
      style={{
        width: size,
        height: size,
        borderRadius: Math.max(8, Math.round(size * 0.28)),
        background: `color-mix(in srgb, ${tint} 14%, var(--card-solid))`,
        boxShadow: `inset 0 0 0 1px color-mix(in srgb, ${tint} 22%, transparent)`,
      }}
    >
      <ProviderGlyph provider={provider} size={Math.round(size * 0.56)} />
    </span>
  );
}
