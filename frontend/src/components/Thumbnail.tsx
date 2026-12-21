import { useEffect, useId, useState, type ReactNode } from 'react';
import type { PreviewArt, RemoteFile } from '../api';
import { cx } from '../lib/cx';
import { providerColor } from '../lib/fileKind';
import { hashString } from '../lib/format';

/**
 * Procedural 16:9 preview artwork for the browser demo.
 *
 * The real desktop app will serve one local 720p thumbnail per file from the
 * daemon (`RemoteFile.thumbnailUrl`). The mock backend has no image bytes, so
 * this component paints crisp inline-SVG artwork instead: photo-like scenes for
 * media, document covers, spreadsheets, code listings and folder art.
 */

const FONT = "'Inter Variable', 'Inter', 'Segoe UI', system-ui, sans-serif";
const MONO = "'SF Mono', 'Cascadia Code', ui-monospace, Menlo, Consolas, monospace";

/* ------------------------------------------------------------------ */
/* Helpers                                                             */
/* ------------------------------------------------------------------ */

function wrap(text: string, maxChars: number, maxLines: number): string[] {
  const words = text.replace(/\s+/g, ' ').trim().split(' ');
  const lines: string[] = [];
  let cur = '';
  for (const w of words) {
    if (!w) continue;
    const next = cur ? `${cur} ${w}` : w;
    if (next.length > maxChars && cur) {
      lines.push(cur);
      cur = w;
      if (lines.length >= maxLines) break;
    } else {
      cur = next;
    }
  }
  if (cur && lines.length < maxLines) lines.push(cur);
  return lines;
}

function hexToRgb(hex: string): [number, number, number] {
  const h = hex.replace('#', '');
  const full = h.length === 3 ? h.split('').map((c) => c + c).join('') : h;
  const n = parseInt(full, 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

function mix(a: string, b: string, t: number): string {
  const [r1, g1, b1] = hexToRgb(a);
  const [r2, g2, b2] = hexToRgb(b);
  const c = (x: number, y: number) => Math.round(x + (y - x) * t).toString(16).padStart(2, '0');
  return `#${c(r1, r2)}${c(g1, g2)}${c(b1, b2)}`;
}

function seedFrom(text: string): number {
  return hashString(text || 'skyfiles');
}

function titleOf(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(0, dot) : name;
}

function extOf(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot + 1).toUpperCase() : '';
}

/* ------------------------------------------------------------------ */
/* Shared shapes                                                       */
/* ------------------------------------------------------------------ */

function CloudShape({ x, y, s = 1, o = 0.7, fill = '#FFFFFF' }: { x: number; y: number; s?: number; o?: number; fill?: string }) {
  return (
    <g transform={`translate(${x} ${y}) scale(${s})`} fill={fill} opacity={o}>
      <ellipse cx="0" cy="0" rx="58" ry="19" />
      <ellipse cx="-22" cy="-10" rx="30" ry="20" />
      <ellipse cx="14" cy="-16" rx="36" ry="24" />
      <ellipse cx="42" cy="-4" rx="24" ry="15" />
    </g>
  );
}

function StarDots({ seed, count = 26, maxY = 180 }: { seed: number; count?: number; maxY?: number }) {
  const dots: ReactNode[] = [];
  for (let i = 0; i < count; i += 1) {
    const x = ((seed + i * 97) % 620) + 10;
    const y = ((seed * 7 + i * 53) % maxY) + 8;
    const r = 0.7 + ((seed + i * 31) % 10) / 9;
    dots.push(<circle key={i} cx={x} cy={y} r={r} fill="#FFFFFF" opacity={0.35 + ((i * 13) % 6) / 10} />);
  }
  return <g>{dots}</g>;
}

/* ------------------------------------------------------------------ */
/* Photo-like scenes                                                   */
/* ------------------------------------------------------------------ */

function SkyHeroArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('sky')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#0A3A9A" />
          <stop offset="0.36" stopColor="#1A68DA" />
          <stop offset="0.62" stopColor="#63B4FB" />
          <stop offset="0.8" stopColor="#FFD3A6" />
          <stop offset="1" stopColor="#FFAE75" />
        </linearGradient>
        <radialGradient id={u('glow')} cx="0.5" cy="0.5" r="0.5">
          <stop offset="0" stopColor="#FFF8EC" stopOpacity="1" />
          <stop offset="0.3" stopColor="#FFE3BF" stopOpacity="0.8" />
          <stop offset="1" stopColor="#FFD0A0" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={u('hill1')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#2C6BD4" />
          <stop offset="1" stopColor="#0B318A" />
        </linearGradient>
        <linearGradient id={u('hill2')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#123E97" />
          <stop offset="1" stopColor="#061F5F" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('sky')})`} />
      <circle cx="492" cy="212" r="150" fill={`url(#${u('glow')})`} />
      <circle cx="492" cy="212" r="46" fill="#FFF8EC" />
      <CloudShape x={420} y={96} s={0.85} o={0.34} />
      <CloudShape x={590} y={140} s={0.7} o={0.28} />
      <CloudShape x={330} y={246} s={1.25} o={0.3} />
      <CloudShape x={560} y={262} s={1.1} o={0.36} />
      <CloudShape x={70} y={300} s={1.1} o={0.22} />
      <path d="M0 312C110 280 210 288 320 304S530 322 640 294V360H0Z" fill={`url(#${u('hill1')})`} opacity="0.92" />
      <path d="M0 334C140 310 300 326 430 332S580 330 640 320V360H0Z" fill={`url(#${u('hill2')})`} />
      <g fontFamily={FONT}>
        <rect x="48" y="46" width="98" height="24" rx="12" fill="#FFFFFF" fillOpacity="0.16" stroke="#FFFFFF" strokeOpacity="0.38" />
        <circle cx="64" cy="58" r="4.5" fill="#FFE0B5" />
        <text x="75" y="62" fontSize="10" fontWeight="700" letterSpacing="1.9" fill="#FFFFFF">SKYFILES</text>
        <text x="46" y="142" fontSize="47" fontWeight="720" letterSpacing="-1.8" fill="#FFFFFF">Every cloud,</text>
        <text x="46" y="194" fontSize="47" fontWeight="720" letterSpacing="-1.8" fill="#FFFFFF">one sky.</text>
        <text x="49" y="224" fontSize="13" fontWeight="500" fill="#EAF4FF" fillOpacity="0.9">All your clouds. One calm, unified place.</text>
        <rect x="48" y="246" width="130" height="36" rx="18" fill="#FFFFFF" />
        <text x="113" y="269" textAnchor="middle" fontSize="12.5" fontWeight="650" fill="#0B4CC2">Open SkyFiles</text>
      </g>
    </>
  );
}

function TeamArt({ u }: { u: (k: string) => string }) {
  const people = [
    { x: 148, skin: '#F0C4A0', hair: '#2B1B12', shirt: '#2563EB', style: 'short' },
    { x: 262, skin: '#9C6644', hair: '#16100C', shirt: '#F59E0B', style: 'bun' },
    { x: 378, skin: '#EDB58E', hair: '#5B3A22', shirt: '#0D9488', style: 'long' },
    { x: 494, skin: '#C98B62', hair: '#1F1410', shirt: '#E4573D', style: 'curly' },
  ];
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#F7E9DA" />
          <stop offset="0.55" stopColor="#E9EDF4" />
          <stop offset="1" stopColor="#D6E4F5" />
        </linearGradient>
        <linearGradient id={u('win')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#58A6F5" />
          <stop offset="0.65" stopColor="#BFE1FF" />
          <stop offset="1" stopColor="#FFE2C2" />
        </linearGradient>
        <linearGradient id={u('table')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#E8CBA9" />
          <stop offset="1" stopColor="#C99E74" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      {/* window */}
      <rect x="336" y="26" width="268" height="192" rx="14" fill={`url(#${u('win')})`} />
      <circle cx="520" cy="94" r="30" fill="#FFF4DF" opacity="0.95" />
      <CloudShape x={430} y={128} s={0.7} o={0.55} />
      <path d="M336 176C400 150 470 168 530 152S600 138 604 146V218H336Z" fill="#7CA7DB" opacity="0.55" />
      <g stroke="#FFF8F0" strokeWidth="7" opacity="0.9">
        <path d="M470 26V218M336 122H604" />
      </g>
      <rect x="336" y="26" width="268" height="192" rx="14" fill="none" stroke="#FFFFFF" strokeWidth="6" />
      {/* wall picture */}
      <rect x="46" y="44" width="118" height="142" rx="6" fill="#FFFDF9" />
      <rect x="54" y="52" width="102" height="126" rx="3" fill="#EAF3FD" />
      <circle cx="124" cy="86" r="17" fill="#FFD49E" />
      <path d="M62 158C80 134 100 146 116 130S140 124 148 118V172H62Z" fill="#4E93E6" />
      <rect x="46" y="44" width="118" height="142" rx="6" fill="none" stroke="#C79E77" strokeWidth="5" />
      {/* plant */}
      <path d="M600 210C616 186 634 178 636 160 618 164 604 180 600 210Z" fill="#2F9E75" />
      <path d="M596 214C578 192 560 190 552 174 574 174 590 188 596 214Z" fill="#3DB389" />
      <path d="M590 220C600 204 616 202 624 194 612 194 596 202 590 220Z" fill="#1F7A5C" />
      <path d="M572 248H622L616 300H578Z" fill="#D9825B" />
      <rect x="568" y="240" width="58" height="12" rx="5" fill="#E89873" />
      {/* people */}
      {people.map((p, idx) => (
        <g key={p.x}>
          {p.style === 'long' ? <path d={`M${p.x - 30} 186C${p.x - 34} 142 ${p.x + 34} 142 ${p.x + 30} 186Z`} fill={p.hair} /> : null}
          {p.style === 'bun' ? <circle cx={p.x + 4} cy={idx === 1 ? 144 : 150} r="11" fill={p.hair} /> : null}
          <rect x={p.x - 40} y="206" width="80" height="76" rx="28" fill={p.shirt} />
          <path d={`M${p.x - 12} 208C${p.x - 10} 222 ${p.x + 10} 222 ${p.x + 12} 208Z`} fill={p.skin} />
          <circle cx={p.x} cy="176" r="25" fill={p.skin} />
          {p.style === 'short' ? <path d={`M${p.x - 25} 172C${p.x - 25} 144 ${p.x + 25} 144 ${p.x + 25} 172C${p.x + 12} 160 ${p.x - 10} 160 ${p.x - 25} 172Z`} fill={p.hair} /> : null}
          {p.style === 'bun' ? <path d={`M${p.x - 25} 170C${p.x - 22} 148 ${p.x + 22} 148 ${p.x + 25} 170C${p.x + 8} 158 ${p.x - 8} 158 ${p.x - 25} 170Z`} fill={p.hair} /> : null}
          {p.style === 'long' ? <path d={`M${p.x - 26} 168C${p.x - 20} 146 ${p.x + 20} 146 ${p.x + 26} 168C${p.x + 16} 156 ${p.x - 16} 156 ${p.x - 26} 168Z`} fill={p.hair} /> : null}
          {p.style === 'curly' ? (
            <g fill={p.hair}>
              <circle cx={p.x - 18} cy="160" r="12" />
              <circle cx={p.x - 4} cy="151" r="13" />
              <circle cx={p.x + 12} cy="154" r="13" />
              <circle cx={p.x + 22} cy="166" r="10" />
            </g>
          ) : null}
        </g>
      ))}
      {/* table */}
      <rect x="62" y="264" width="516" height="18" rx="9" fill={`url(#${u('table')})`} />
      <rect x="92" y="282" width="14" height="66" fill="#B98D63" />
      <rect x="534" y="282" width="14" height="66" fill="#B98D63" />
      {/* laptops & mugs */}
      {[148, 262, 378, 494].map((x) => (
        <g key={x}>
          <rect x={x - 34} y="236" width="68" height="34" rx="5" fill="#1E293B" />
          <rect x={x - 29} y="240" width="58" height="24" rx="3" fill="#33507A" />
          <rect x={x - 40} y="268" width="80" height="5" rx="2.5" fill="#94A3B8" />
        </g>
      ))}
      <rect x="310" y="252" width="18" height="18" rx="4" fill="#FFFFFF" />
      <path d="M328 257H335A5 5 0 0 1 335 267H328" fill="none" stroke="#FFFFFF" strokeWidth="3" />
      <path d="M314 244C314 238 320 238 320 244M321 244C321 238 327 238 327 244" fill="none" stroke="#CBD5E1" strokeWidth="2" strokeLinecap="round" />
    </>
  );
}

function SunriseArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('sky')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#0C1736" />
          <stop offset="0.34" stopColor="#2C3F80" />
          <stop offset="0.62" stopColor="#C8707C" />
          <stop offset="0.82" stopColor="#FFC08F" />
          <stop offset="1" stopColor="#FFD9AE" />
        </linearGradient>
        <radialGradient id={u('glow')} cx="0.5" cy="0.5" r="0.5">
          <stop offset="0" stopColor="#FFF0D2" stopOpacity="1" />
          <stop offset="0.4" stopColor="#FFB587" stopOpacity="0.55" />
          <stop offset="1" stopColor="#FF9D74" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={u('lake')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#FFC697" />
          <stop offset="0.22" stopColor="#B47C91" />
          <stop offset="0.55" stopColor="#44508F" />
          <stop offset="1" stopColor="#131E45" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('sky')})`} />
      <StarDots seed={7} count={20} maxY={130} />
      <circle cx="322" cy="212" r="120" fill={`url(#${u('glow')})`} />
      <circle cx="322" cy="208" r="34" fill="#FFF2D8" />
      <ellipse cx="180" cy="190" rx="90" ry="9" fill="#FFB58D" opacity="0.42" />
      <ellipse cx="470" cy="178" rx="110" ry="8" fill="#E79A9A" opacity="0.34" />
      <ellipse cx="390" cy="200" rx="70" ry="6" fill="#FFD2AC" opacity="0.4" />
      {/* mountains */}
      <path d="M0 224 78 170 140 200 222 140 292 192 366 150 440 196 520 156 596 190 640 172V232H0Z" fill="#3A4A86" />
      <path d="M0 232 96 190 176 214 262 168 340 212 430 180 512 214 592 186 640 206V236H0Z" fill="#232F62" />
      <path d="M222 140 240 156 230 160 222 152 212 162 204 154Z" fill="#F2ECFF" opacity="0.72" />
      <path d="M366 150 384 166 372 170 364 162 354 172 346 164Z" fill="#F2ECFF" opacity="0.6" />
      <path d="M0 236C110 218 200 232 300 228S500 226 640 220V246H0Z" fill="#131C44" />
      <rect y="228" width="640" height="132" fill={`url(#${u('lake')})`} />
      <ellipse cx="322" cy="242" rx="86" ry="7" fill="#FFE2BB" opacity="0.75" />
      <ellipse cx="322" cy="262" rx="120" ry="5" fill="#FFD0A6" opacity="0.32" />
      <ellipse cx="250" cy="286" rx="90" ry="4" fill="#FFFFFF" opacity="0.14" />
      <ellipse cx="430" cy="306" rx="130" ry="5" fill="#FFFFFF" opacity="0.1" />
      <ellipse cx="180" cy="330" rx="150" ry="5" fill="#FFFFFF" opacity="0.08" />
      <path d="M0 360V300C60 292 110 318 160 360Z" fill="#0B1330" />
      <path d="M640 360V312C580 306 540 326 500 360Z" fill="#0B1330" />
    </>
  );
}

function WorkspaceArt({ u }: { u: (k: string) => string }) {
  const swatches = [
    { x: 40, y: 46, fill: '#0EA5E9', label: 'sky 500' },
    { x: 122, y: 40, fill: '#0C4A6E', label: 'ink 900' },
    { x: 46, y: 132, fill: '#67E8F9', label: 'cyan 300' },
    { x: 128, y: 128, fill: '#FDBA74', label: 'sunrise' },
    { x: 44, y: 220, fill: '#F1F5F9', label: 'mist' },
    { x: 130, y: 218, fill: '#1D4ED8', label: 'blue 700' },
  ];
  return (
    <>
      <defs>
        <linearGradient id={u('desk')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#EDF1F6" />
          <stop offset="1" stopColor="#DCE4EE" />
        </linearGradient>
        <linearGradient id={u('book')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#FFFFFF" />
          <stop offset="1" stopColor="#F1F5FA" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('desk')})`} />
      {/* swatch cards */}
      {swatches.map((s) => (
        <g key={s.label} transform={`rotate(${s.x < 100 ? -4 : 3} ${s.x + 36} ${s.y + 36})`}>
          <rect x={s.x + 3} y={s.y + 5} width="72" height="78" rx="10" fill="#0F172A" opacity="0.10" />
          <rect x={s.x} y={s.y} width="72" height="78" rx="10" fill={s.fill} stroke="#FFFFFF" strokeOpacity="0.7" />
        </g>
      ))}
      {/* sketchbook */}
      <g transform="rotate(-2 366 180)">
        <rect x="258" y="36" width="226" height="292" rx="14" fill="#0F172A" opacity="0.16" transform="translate(6 8)" />
        <rect x="254" y="32" width="226" height="290" rx="14" fill={`url(#${u('book')})`} />
        <g fill="none" stroke="#CBD5E1" strokeWidth="3">
          {[68, 100, 132, 164, 196, 228, 260, 292].map((y) => (
            <circle key={y} cx="272" cy={y} r="6" />
          ))}
        </g>
        <g stroke="#0EA5E9" fill="none" strokeLinecap="round" strokeLinejoin="round">
          <path d="M330 128C330 108 352 96 370 104C378 78 418 76 428 104C450 102 462 120 458 138C452 152 438 158 424 158H336C312 158 300 138 314 122C320 114 326 116 330 128Z" strokeWidth="5" />
          <circle cx="430" cy="82" r="14" strokeWidth="4" stroke="#FB923C" />
        </g>
        <g stroke="#E2E8F0" strokeWidth="4" strokeLinecap="round">
          <path d="M306 192H436M306 212H410M306 232H440M306 252H380" />
        </g>
        <g>
          <rect x="310" y="274" width="34" height="22" rx="6" fill="#0EA5E9" />
          <rect x="352" y="274" width="34" height="22" rx="6" fill="#38BDF8" />
          <rect x="394" y="274" width="34" height="22" rx="6" fill="#FDBA74" />
          <rect x="436" y="274" width="20" height="22" rx="6" fill="#0F172A" />
        </g>
      </g>
      {/* sticky note */}
      <g transform="rotate(5 548 250)">
        <rect x="502" y="204" width="104" height="100" rx="6" fill="#0F172A" opacity="0.12" transform="translate(4 6)" />
        <rect x="500" y="200" width="104" height="100" rx="6" fill="#FDE68A" />
        <path d="M516 226H584M516 242H572M516 258H560" stroke="#B45309" strokeWidth="4" strokeLinecap="round" opacity="0.55" />
      </g>
      {/* leaves */}
      <g>
        <path d="M598 30C630 44 640 80 630 112 598 100 584 66 598 30Z" fill="#2F9E75" />
        <path d="M588 64C608 78 612 100 606 122 586 112 578 88 588 64Z" fill="#3DB389" />
        <path d="M600 36C606 62 614 84 628 108" stroke="#1F7A5C" strokeWidth="2.5" fill="none" />
      </g>
      {/* pencil */}
      <g transform="rotate(34 120 322)">
        <rect x="20" y="300" width="150" height="16" rx="4" fill="#F59E0B" />
        <rect x="20" y="300" width="150" height="5" rx="2" fill="#FCD34D" />
        <path d="M170 300 196 308 170 316Z" fill="#F5D0A9" />
        <path d="M189 306 196 308 189 310Z" fill="#1F2937" />
        <rect x="10" y="300" width="14" height="16" rx="4" fill="#FB7185" />
      </g>
    </>
  );
}

function MountainArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('sky')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#1E63D0" />
          <stop offset="0.5" stopColor="#79B6FA" />
          <stop offset="1" stopColor="#DCEBFF" />
        </linearGradient>
        <linearGradient id={u('water')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#6CABEE" />
          <stop offset="1" stopColor="#22509E" />
        </linearGradient>
        <linearGradient id={u('peak')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#FFFFFF" />
          <stop offset="0.42" stopColor="#D6E6FC" />
          <stop offset="1" stopColor="#5E82C6" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('sky')})`} />
      <circle cx="520" cy="78" r="44" fill="#FFF7E4" opacity="0.9" />
      <CloudShape x={120} y={86} s={0.9} o={0.55} />
      <CloudShape x={410} y={118} s={0.7} o={0.4} />
      <path d="M0 228 96 150 166 196 268 96 352 178 426 122 512 190 580 152 640 196V250H0Z" fill="#7E9FD8" />
      <path d="M268 96 304 134 280 142 264 128 246 146 226 132Z" fill={`url(#${u('peak')})`} />
      <path d="M96 150 124 172 106 180 94 166 78 182 62 170Z" fill={`url(#${u('peak')})`} />
      <path d="M426 122 452 146 434 152 422 140 408 154 394 142Z" fill={`url(#${u('peak')})`} />
      <path d="M0 250 120 196 210 236 322 166 412 226 512 186 600 232 640 214V258H0Z" fill="#3E66B0" />
      <path d="M322 166 352 190 332 198 318 184 300 202 282 188Z" fill={`url(#${u('peak')})`} />
      {/* pines */}
      <g fill="#1B3C74">
        {[20, 52, 84, 116, 148, 180, 520, 552, 584, 616].map((x, i) => (
          <path key={x} d={`M${x} ${254 - (i % 2) * 8}l-15 36h9l-11 24h34l-11-24h9z`} />
        ))}
      </g>
      <path d="M0 258C130 246 250 262 360 254S540 250 640 256V264H0Z" fill="#173461" />
      <rect y="258" width="640" height="102" fill={`url(#${u('water')})`} />
      <path d="M268 264 300 316 250 320 220 300Z" fill="#BFD8FA" opacity="0.28" />
      <path d="M426 264 458 306 420 318 396 296Z" fill="#BFD8FA" opacity="0.22" />
      <g stroke="#FFFFFF" strokeLinecap="round" opacity="0.3">
        <path d="M60 286H180" strokeWidth="3" />
        <path d="M420 296H560" strokeWidth="3" />
        <path d="M140 320H280" strokeWidth="4" />
        <path d="M460 334H600" strokeWidth="3" />
        <path d="M40 344H120" strokeWidth="3" />
      </g>
      <g fill="#FDE68A" opacity="0.85">
        <rect x="486" y="310" width="58" height="12" rx="6" />
        <rect x="500" y="298" width="22" height="14" rx="4" fill="#FFFFFF" />
        <rect x="496" y="322" width="46" height="5" rx="2.5" fill="#0F2B5B" opacity="0.5" />
      </g>
    </>
  );
}

function DinnerArt({ u }: { u: (k: string) => string }) {
  const bokeh = [
    [70, 70, 26, 0.26], [140, 140, 14, 0.2], [210, 60, 20, 0.16], [540, 86, 30, 0.22],
    [590, 180, 16, 0.26], [110, 220, 18, 0.14], [470, 160, 12, 0.28], [380, 48, 16, 0.16],
    [560, 250, 22, 0.12], [40, 160, 12, 0.2], [610, 40, 12, 0.24], [300, 70, 10, 0.18],
  ];
  return (
    <>
      <defs>
        <radialGradient id={u('bg')} cx="0.5" cy="0.38" r="0.8">
          <stop offset="0" stopColor="#8A4A34" />
          <stop offset="0.45" stopColor="#5A2D29" />
          <stop offset="1" stopColor="#24121B" />
        </radialGradient>
        <radialGradient id={u('candle')} cx="0.5" cy="0.5" r="0.5">
          <stop offset="0" stopColor="#FFE7A8" stopOpacity="0.9" />
          <stop offset="1" stopColor="#FFB45E" stopOpacity="0" />
        </radialGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      {bokeh.map(([x, y, r, o], i) => (
        <circle key={i} cx={x} cy={y} r={r} fill={i % 3 === 0 ? '#FFD9A0' : i % 3 === 1 ? '#FFB37A' : '#FFE9C9'} opacity={o} />
      ))}
      {/* string lights */}
      <path d="M-10 26C120 86 260 70 380 44S580 24 650 70" fill="none" stroke="#1B0E14" strokeWidth="2.5" opacity="0.7" />
      {[60, 130, 200, 270, 340, 410, 480, 550, 610].map((x, i) => {
        const y = 34 + Math.sin((x / 640) * Math.PI) * 34 - (i > 4 ? (x - 380) * 0.08 : 0) + (i > 6 ? 14 : 0);
        return (
          <g key={x}>
            <circle cx={x} cy={y + 5} r="14" fill="#FFD48A" opacity="0.28" />
            <circle cx={x} cy={y + 5} r="4.5" fill="#FFE7B5" />
          </g>
        );
      })}
      {/* table */}
      <rect y="282" width="640" height="78" fill="#1D0F16" opacity="0.72" />
      <ellipse cx="320" cy="290" rx="150" ry="14" fill="#F3E3D3" opacity="0.9" />
      <ellipse cx="320" cy="286" rx="150" ry="12" fill="#FFF4E8" />
      {/* cake */}
      <rect x="262" y="214" width="116" height="70" rx="14" fill="#FFF0E0" />
      <rect x="262" y="214" width="116" height="22" rx="11" fill="#FFD7C0" />
      {[272, 294, 318, 342, 360].map((x, i) => (
        <rect key={x} x={x} y="232" width="10" height={i % 2 === 0 ? 16 : 11} rx="5" fill="#FFD7C0" />
      ))}
      <rect x="262" y="262" width="116" height="6" fill="#F6C8AE" opacity="0.7" />
      {/* candles */}
      {[292, 318, 344].map((x, i) => (
        <g key={x}>
          <circle cx={x + 3} cy={i === 1 ? 172 : 178} r="26" fill={`url(#${u('candle')})`} />
          <rect x={x} y={i === 1 ? 186 : 192} width="6.5" height={i === 1 ? 30 : 24} rx="3" fill={['#38BDF8', '#FBBF24', '#FB7185'][i]} />
          <path d={`M${x + 3.2} ${i === 1 ? 176 : 183}c6 7 5 14 0 14s-6-7 0-14z`} fill="#FFD166" />
          <path d={`M${x + 3.2} ${i === 1 ? 181 : 188}c3 4 2.5 8 0 8s-2.5-4 0-8z`} fill="#FFF7D6" />
        </g>
      ))}
      {/* plates & glasses */}
      <ellipse cx="128" cy="292" rx="66" ry="12" fill="#FFF4E8" opacity="0.85" />
      <ellipse cx="128" cy="289" rx="46" ry="7" fill="#F4D7C0" opacity="0.7" />
      <ellipse cx="512" cy="294" rx="66" ry="12" fill="#FFF4E8" opacity="0.85" />
      <ellipse cx="512" cy="291" rx="46" ry="7" fill="#F4D7C0" opacity="0.7" />
      <path d="M206 250l6 34h14l6-34z" fill="#FFFFFF" opacity="0.5" />
      <path d="M408 250l6 34h14l6-34z" fill="#FFFFFF" opacity="0.5" />
      <rect x="213" y="264" width="14" height="18" rx="4" fill="#F59E0B" opacity="0.6" />
      <rect x="415" y="264" width="14" height="18" rx="4" fill="#FB7185" opacity="0.6" />
    </>
  );
}

const SCENIC_PALETTES = [
  { a: '#1B4FC4', b: '#5CB0F8', c: '#FFD6A8', far: '#3E74D8', mid: '#2552B2', near: '#173B89', water: '#1E4E9E', sun: '#FFF5DE' },
  { a: '#0B2A5B', b: '#2F7BD9', c: '#FFBC8E', far: '#44599F', mid: '#2C3D7B', near: '#1A2658', water: '#243B73', sun: '#FFE9CC' },
  { a: '#0B4C66', b: '#3FB6C7', c: '#FFE2B8', far: '#2F8198', mid: '#1C6279', near: '#124759', water: '#1C6D85', sun: '#FFF8E6' },
];

function ScenicArt({ u, seed }: { u: (k: string) => string; seed: number }) {
  const p = SCENIC_PALETTES[seed % SCENIC_PALETTES.length];
  const variant = (seed >> 3) % 3;
  const sunX = 130 + (seed % 380);
  return (
    <>
      <defs>
        <linearGradient id={u('sky')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor={p.a} />
          <stop offset="0.55" stopColor={p.b} />
          <stop offset="1" stopColor={p.c} />
        </linearGradient>
        <linearGradient id={u('water')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor={p.b} />
          <stop offset="1" stopColor={p.water} />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('sky')})`} />
      <circle cx={sunX} cy="118" r="76" fill={p.sun} opacity="0.22" />
      <circle cx={sunX} cy="118" r="34" fill={p.sun} />
      <CloudShape x={sunX - 150} y={92} s={0.8} o={0.42} />
      <CloudShape x={sunX + 150} y={132} s={0.66} o={0.3} />
      {variant === 0 ? (
        <path d="M0 238 110 164 200 214 306 138 396 206 490 162 578 212 640 186V248H0Z" fill={p.far} />
      ) : variant === 1 ? (
        <path d="M0 244C96 196 150 220 236 186S380 142 462 190 560 162 640 190V250H0Z" fill={p.far} />
      ) : (
        <path d="M0 232 84 198 168 216 250 176 336 210 430 170 520 206 600 184 640 196V248H0Z" fill={p.far} />
      )}
      <path d="M0 256 120 214 220 240 330 196 440 236 540 208 640 234V262H0Z" fill={p.mid} />
      <path d="M0 268C140 246 280 262 420 256S560 254 640 258V360H0Z" fill={p.near} />
      <rect y="262" width="640" height="98" fill={`url(#${u('water')})`} />
      <ellipse cx={sunX} cy="276" rx="80" ry="6" fill={p.sun} opacity="0.6" />
      <g stroke="#FFFFFF" strokeLinecap="round" opacity="0.26">
        <path d="M80 300H200" strokeWidth="3" />
        <path d="M380 312H520" strokeWidth="3" />
        <path d="M180 332H340" strokeWidth="4" />
      </g>
    </>
  );
}

function AuroraArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('sky')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#050B1C" />
          <stop offset="0.55" stopColor="#0C2140" />
          <stop offset="1" stopColor="#123B57" />
        </linearGradient>
        <linearGradient id={u('aur1')} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#34D399" stopOpacity="0" />
          <stop offset="0.3" stopColor="#5EEAD4" />
          <stop offset="0.7" stopColor="#22D3EE" />
          <stop offset="1" stopColor="#38BDF8" stopOpacity="0" />
        </linearGradient>
        <linearGradient id={u('aur2')} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#22D3EE" stopOpacity="0" />
          <stop offset="0.45" stopColor="#7DD3FC" />
          <stop offset="1" stopColor="#34D399" stopOpacity="0" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('sky')})`} />
      <StarDots seed={23} count={42} maxY={240} />
      <circle cx="520" cy="66" r="20" fill="#F8FAFC" opacity="0.92" />
      <circle cx="520" cy="66" r="36" fill="#E0F2FE" opacity="0.12" />
      <g fill="none" strokeLinecap="round">
        <path d="M-30 150C110 60 240 190 390 92S580 64 680 118" stroke={`url(#${u('aur1')})`} strokeWidth="64" opacity="0.2" />
        <path d="M-30 150C110 60 240 190 390 92S580 64 680 118" stroke={`url(#${u('aur1')})`} strokeWidth="30" opacity="0.62" />
        <path d="M-40 84C100 160 250 30 410 118S610 96 690 60" stroke={`url(#${u('aur2')})`} strokeWidth="48" opacity="0.18" />
        <path d="M-40 84C100 160 250 30 410 118S610 96 690 60" stroke={`url(#${u('aur2')})`} strokeWidth="20" opacity="0.5" />
      </g>
      <path d="M0 268 92 214 170 246 268 186 352 242 448 204 540 248 610 222 640 238V300H0Z" fill="#081428" />
      <path d="M268 186 292 208 274 214 262 202 246 216 232 204Z" fill="#B7D3FF" opacity="0.6" />
      <path d="M448 204 468 222 452 228 442 218 430 230 418 220Z" fill="#B7D3FF" opacity="0.5" />
      <rect y="272" width="640" height="88" fill="#061124" />
      <g stroke="#7DD3FC" opacity="0.2" strokeLinecap="round">
        <path d="M120 298H260" strokeWidth="3" />
        <path d="M340 314H500" strokeWidth="3" />
        <path d="M180 336H360" strokeWidth="4" />
      </g>
      <ellipse cx="320" cy="290" rx="200" ry="16" fill="#5EEAD4" opacity="0.08" />
    </>
  );
}

function UiShotArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#BFD9F8" />
          <stop offset="0.55" stopColor="#E4EEFB" />
          <stop offset="1" stopColor="#FCE6D2" />
        </linearGradient>
        <linearGradient id={u('side')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#EAF3FF" />
          <stop offset="1" stopColor="#D6E8FF" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="70" cy="310" r="120" fill="#38BDF8" opacity="0.2" />
      <circle cx="590" cy="60" r="100" fill="#FDBA74" opacity="0.28" />
      <rect x="76" y="34" width="488" height="318" rx="14" fill="#0F172A" opacity="0.18" transform="translate(8 10)" />
      <rect x="72" y="24" width="488" height="316" rx="14" fill="#FFFFFF" />
      <rect x="72" y="24" width="488" height="32" rx="14" fill="#F1F5FA" />
      <rect x="72" y="42" width="488" height="14" fill="#F1F5FA" />
      <circle cx="92" cy="40" r="4.5" fill="#FB7185" />
      <circle cx="106" cy="40" r="4.5" fill="#FBBF24" />
      <circle cx="120" cy="40" r="4.5" fill="#34D399" />
      <rect x="72" y="56" width="124" height="284" fill={`url(#${u('side')})`} />
      <circle cx="92" cy="82" r="9" fill="#1D8FF0" />
      <rect x="106" y="77" width="52" height="9" rx="4.5" fill="#0F172A" opacity="0.82" />
      {[116, 140, 164, 188].map((y, i) => (
        <g key={y}>
          <rect x={84} y={y} width="100" height={i === 3 ? 24 : 8} rx="4" fill={i === 3 ? '#2563EB' : '#94A3B8'} opacity={i === 3 ? 0.9 : 0.4} />
        </g>
      ))}
      <rect x="216" y="78" width="92" height="11" rx="5.5" fill="#0F172A" opacity="0.86" />
      <rect x="216" y="98" width="170" height="7" rx="3.5" fill="#94A3B8" opacity="0.5" />
      <rect x="466" y="76" width="74" height="26" rx="13" fill="#2563EB" />
      <rect x="482" y="86" width="42" height="6" rx="3" fill="#FFFFFF" opacity="0.9" />
      {[0, 1].map((i) => (
        <g key={i} transform={`translate(${216 + i * 166} 126)`}>
          <rect width="156" height="184" rx="12" fill="#F8FAFD" stroke="#DCE6F2" />
          <rect x="14" y="14" width="42" height="42" rx="11" fill={i === 0 ? '#E0F2FE' : '#FFF1E2'} />
          <circle cx="35" cy="35" r="10" fill={i === 0 ? '#0EA5E9' : '#E8730C'} />
          <rect x="14" y="70" width="82" height="10" rx="5" fill="#0F172A" opacity="0.82" />
          <rect x="14" y="88" width="112" height="7" rx="3.5" fill="#94A3B8" opacity="0.5" />
          <rect x="14" y="112" width="128" height="34" rx="8" fill="#EEF4FB" />
          <rect x="24" y="124" width="74" height="6" rx="3" fill="#64748B" opacity="0.65" />
          <rect x="14" y="154" width="60" height="18" rx="9" fill={i === 0 ? '#DCFCE7' : '#E0F2FE'} />
          <circle cx="24" cy="163" r="3.5" fill="#16A34A" />
          <rect x="32" y="160" width="34" height="5" rx="2.5" fill="#15803D" opacity="0.8" />
          <rect x="108" y="154" width="34" height="18" rx="9" fill="#E2E8F0" />
        </g>
      ))}
    </>
  );
}

function LogoDraftArt({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <pattern id={u('grid')} width="32" height="32" patternUnits="userSpaceOnUse">
          <path d="M32 0H0V32" fill="none" stroke="#C7D6EA" strokeWidth="1" />
        </pattern>
        <linearGradient id={u('blue')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#38BDF8" />
          <stop offset="1" stopColor="#1D5FD8" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill="#F2F6FB" />
      <rect width="640" height="360" fill={`url(#${u('grid')})`} opacity="0.7" />
      <circle cx="320" cy="172" r="128" fill="none" stroke="#94A3B8" strokeWidth="1.5" strokeDasharray="5 7" />
      <line x1="192" y1="172" x2="448" y2="172" stroke="#94A3B8" strokeDasharray="4 6" strokeWidth="1.5" />
      <line x1="320" y1="44" x2="320" y2="300" stroke="#94A3B8" strokeDasharray="4 6" strokeWidth="1.5" />
      <path d="M226 212C214 190 228 164 254 162C262 122 312 108 340 138C368 128 398 146 400 174C424 176 438 196 428 216H238C232 216 228 214 226 212Z" fill="url(#blue)" opacity="0.16" />
      <path d="M232 214C220 194 234 168 260 166C268 126 318 112 346 142C374 132 404 150 406 178C430 180 444 200 434 220H244C238 220 234 218 232 214Z" fill="none" stroke={`url(#${u('blue')})`} strokeWidth="6" strokeLinejoin="round" strokeLinecap="round" />
      <circle cx="398" cy="112" r="24" fill="#FDBA74" opacity="0.9" />
      <g stroke="#0F172A" strokeWidth="1.6" opacity="0.6">
        <path d="M140 250H500" />
        <path d="M140 244V256M500 244V256" />
      </g>
      <g fontFamily={MONO} fontSize="10" fill="#64748B">
        <text x="140" y="270">construction · 3.2 : 1</text>
        <text x="470" y="270">v04</text>
      </g>
      <g>
        <rect x="452" y="300" width="22" height="22" rx="6" fill="#0EA5E9" />
        <rect x="480" y="300" width="22" height="22" rx="6" fill="#1D5FD8" />
        <rect x="508" y="300" width="22" height="22" rx="6" fill="#FDBA74" />
        <rect x="536" y="300" width="22" height="22" rx="6" fill="#0F172A" />
      </g>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Video posters                                                       */
/* ------------------------------------------------------------------ */

function VideoPoster({ u, preset, seed }: { u: (k: string) => string; preset?: string; seed: number }) {
  if (preset === 'teaser') {
    return (
      <>
        <defs>
          <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#2BB8FF" />
            <stop offset="0.5" stopColor="#1D6FE8" />
            <stop offset="1" stopColor="#0C2F8A" />
          </linearGradient>
          <radialGradient id={u('glow')} cx="0.5" cy="0.5" r="0.5">
            <stop offset="0" stopColor="#FFFFFF" stopOpacity="0.55" />
            <stop offset="1" stopColor="#FFFFFF" stopOpacity="0" />
          </radialGradient>
        </defs>
        <rect width="640" height="360" fill={`url(#${u('bg')})`} />
        <circle cx="500" cy="80" r="190" fill={`url(#${u('glow')})`} />
        <g fill="none" stroke="#FFFFFF" opacity="0.2">
          <circle cx="500" cy="80" r="70" strokeWidth="14" />
          <circle cx="500" cy="80" r="128" strokeWidth="10" />
          <circle cx="500" cy="80" r="190" strokeWidth="7" />
        </g>
        <g fontFamily={FONT} fill="#FFFFFF">
          <text x="44" y="70" fontSize="12" fontWeight="700" letterSpacing="2.6" opacity="0.82">SKYFILES · LAUNCH TEASER</text>
          <text x="42" y="196" fontSize="84" fontWeight="800" letterSpacing="-3">One sky.</text>
          <text x="46" y="240" fontSize="22" fontWeight="500" opacity="0.85">Every cloud, finally together.</text>
        </g>
        <path d="M-20 320C140 250 280 330 440 282S620 268 680 286V380H-20Z" fill="#0A1F63" opacity="0.55" />
      </>
    );
  }
  if (preset === 'film') {
    return (
      <>
        <defs>
          <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#0A1D24" />
            <stop offset="0.55" stopColor="#103A46" />
            <stop offset="1" stopColor="#4A2E1F" />
          </linearGradient>
          <radialGradient id={u('spot')} cx="0.5" cy="0.5" r="0.5">
            <stop offset="0" stopColor="#FFD9A0" stopOpacity="0.75" />
            <stop offset="0.5" stopColor="#FFB26B" stopOpacity="0.28" />
            <stop offset="1" stopColor="#FFB26B" stopOpacity="0" />
          </radialGradient>
        </defs>
        <rect width="640" height="360" fill={`url(#${u('bg')})`} />
        <circle cx="410" cy="150" r="210" fill={`url(#${u('spot')})`} />
        <path d="M0 300C120 250 220 280 340 262S540 236 640 268V360H0Z" fill="#06131A" opacity="0.85" />
        <g fontFamily={FONT} fill="#FFF7EA">
          <text x="44" y="78" fontSize="11.5" fontWeight="700" letterSpacing="2.8" opacity="0.7">A SKYFILES ORIGINAL</text>
          <text x="42" y="212" fontSize="62" fontWeight="760" letterSpacing="-2">Brand Film</text>
          <text x="46" y="248" fontSize="14" opacity="0.72">Director’s cut · 4K master in Studio Archive</text>
        </g>
        <g stroke="#FFFFFF" opacity="0.25" strokeWidth="2">
          <path d="M44 30H96M44 30V54M596 330H544M596 330V306" />
        </g>
      </>
    );
  }
  // product-demo + generic video fallback
  const accent = seed % 2 === 0 ? '#38BDF8' : '#5EEAD4';
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#081226" />
          <stop offset="0.55" stopColor="#102E72" />
          <stop offset="1" stopColor="#1D5FD8" />
        </linearGradient>
        <radialGradient id={u('glow')} cx="0.5" cy="0.5" r="0.5">
          <stop offset="0" stopColor={accent} stopOpacity="0.55" />
          <stop offset="1" stopColor={accent} stopOpacity="0" />
        </radialGradient>
        <linearGradient id={u('card')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#E0F2FE" />
          <stop offset="1" stopColor="#93C5FD" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <ellipse cx="470" cy="80" rx="280" ry="180" fill={`url(#${u('glow')})`} />
      <g opacity="0.16" fill="none" stroke="#FFFFFF">
        <circle cx="90" cy="300" r="120" strokeWidth="1.5" />
        <circle cx="90" cy="300" r="180" strokeWidth="1.5" />
        <circle cx="90" cy="300" r="240" strokeWidth="1.5" />
      </g>
      <g transform="rotate(-2 320 180)">
        <rect x="116" y="46" width="432" height="252" rx="16" fill="#020817" opacity="0.5" transform="translate(10 14)" />
        <rect x="110" y="40" width="432" height="252" rx="16" fill="#FFFFFF" fillOpacity="0.97" />
        <rect x="110" y="40" width="432" height="36" rx="16" fill="#EEF4FB" />
        <rect x="110" y="60" width="432" height="16" fill="#EEF4FB" />
        <circle cx="130" cy="58" r="4.5" fill="#FB7185" />
        <circle cx="144" cy="58" r="4.5" fill="#FBBF24" />
        <circle cx="158" cy="58" r="4.5" fill="#34D399" />
        <rect x="196" y="51" width="150" height="14" rx="7" fill="#DCE7F5" />
        <rect x="110" y="76" width="104" height="216" fill="#EAF3FE" />
        <circle cx="130" cy="102" r="9" fill="#1D8FF0" />
        <rect x="144" y="97" width="48" height="9" rx="4.5" fill="#0F172A" opacity="0.8" />
        {[130, 152, 174, 196, 218].map((y, i) => (
          <rect key={y} x="124" y={y} width={i === 2 ? 76 : 68} height={i === 2 ? 22 : 8} rx="4" fill={i === 2 ? '#2563EB' : '#94A3B8'} opacity={i === 2 ? 0.9 : 0.42} />
        ))}
        <rect x="232" y="100" width="104" height="12" rx="6" fill="#0F172A" opacity="0.85" />
        <rect x="232" y="120" width="160" height="7" rx="3.5" fill="#94A3B8" opacity="0.5" />
        {[0, 1, 2].map((i) => (
          <g key={i} transform={`translate(${232 + i * 96} 144)`}>
            <rect width="86" height="86" rx="11" fill={`url(#${u('card')})`} opacity={i === 2 ? 0.8 : 1} />
            <path d={`M0 58C20 ${42 - i * 5} 44 ${52 + i * 3} 62 44S80 40 86 34V75A11 11 0 0 1 75 86H11A11 11 0 0 1 0 75Z`} fill={i === 0 ? '#3B82F6' : i === 1 ? '#0EA5E9' : '#0D9488'} opacity="0.65" />
            <circle cx="62" cy="22" r="10" fill="#FFF7E0" opacity="0.9" />
          </g>
        ))}
        <rect x="232" y="246" width="150" height="34" rx="10" fill="#F1F5FA" />
        <rect x="246" y="258" width="84" height="8" rx="4" fill="#94A3B8" opacity="0.6" />
        <rect x="470" y="246" width="58" height="34" rx="17" fill="#2563EB" />
        <rect x="486" y="259" width="26" height="7" rx="3.5" fill="#FFFFFF" opacity="0.92" />
      </g>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Documents                                                           */
/* ------------------------------------------------------------------ */

const DOC_PALETTES: [string, string, string][] = [
  ['#0A1E4F', '#1B4FC4', '#8CC0FF'],
  ['#07313A', '#0E7490', '#7DE3E0'],
  ['#3A1A12', '#C2552F', '#FFC59B'],
  ['#18202E', '#475569', '#CBD5E1'],
  ['#072B45', '#0284C7', '#BAE6FD'],
  ['#113222', '#2E7D53', '#B7E4C7'],
  ['#37111F', '#A93B5B', '#FFC2CF'],
];

function GenericDocCover({ u, title, pages, seed }: { u: (k: string) => string; title: string; pages?: number; seed: number }) {
  const [c0, c1, c2] = DOC_PALETTES[seed % DOC_PALETTES.length];
  const lines = wrap(title, 15, 3);
  const fs = lines.length > 2 ? 28 : 34;
  const startY = lines.length > 2 ? 128 : 142;
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor={c0} />
          <stop offset="1" stopColor={c1} />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="560" cy="64" r="180" fill={c2} opacity="0.12" />
      <circle cx="560" cy="64" r="112" fill="none" stroke={c2} strokeOpacity="0.28" strokeWidth="2" />
      <circle cx="600" cy="300" r="120" fill={c2} opacity="0.08" />
      <g fontFamily={FONT}>
        <text x="46" y="64" fontSize="10.5" fontWeight="700" letterSpacing="2.2" fill={c2} opacity="0.92">
          {`PDF DOCUMENT${pages ? ` · ${pages} PAGES` : ''}`}
        </text>
        {lines.map((l, i) => (
          <text key={i} x="44" y={startY + i * (fs + 8)} fontSize={fs} fontWeight="700" letterSpacing="-0.8" fill="#FFFFFF">
            {l}
          </text>
        ))}
        <rect x="46" y={startY + lines.length * (fs + 8) + 4} width="52" height="4" rx="2" fill={c2} />
        <circle cx="58" cy="322" r="10" fill="#FFFFFF" fillOpacity="0.18" />
        <circle cx="58" cy="322" r="4.5" fill="#FFE2BC" />
        <text x="76" y="326" fontSize="11.5" fontWeight="600" fill="#FFFFFF" opacity="0.86">SkyFiles</text>
        <text x="592" y="326" textAnchor="end" fontFamily={MONO} fontSize="9.5" fill={c2} opacity="0.8">LOCAL THUMBNAIL · 720p</text>
      </g>
    </>
  );
}

function RoadmapCover({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#081A45" />
          <stop offset="0.55" stopColor="#123FA6" />
          <stop offset="1" stopColor="#2B74EA" />
        </linearGradient>
        <linearGradient id={u('line')} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#7DD3FC" />
          <stop offset="1" stopColor="#FDE68A" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="556" cy="50" r="170" fill="#7DD3FC" opacity="0.1" />
      <path d="M360 320C430 300 470 250 500 210S560 140 620 100" fill="none" stroke="#FFFFFF" strokeOpacity="0.12" strokeWidth="46" />
      <g fontFamily={FONT}>
        <text x="44" y="66" fontSize="10.5" fontWeight="700" letterSpacing="2.4" fill="#9CC8FF">PRODUCT STRATEGY · Q4 2026</text>
        <text x="42" y="134" fontSize="42" fontWeight="740" letterSpacing="-1.4" fill="#FFFFFF">Q4 Product</text>
        <text x="42" y="182" fontSize="42" fontWeight="740" letterSpacing="-1.4" fill="#FFFFFF">Roadmap</text>
        <text x="45" y="212" fontSize="12.5" fontWeight="500" fill="#C7DCFF" fillOpacity="0.9">Priorities, milestones &amp; launch gates</text>
        <path d="M372 268C424 250 438 208 472 194S544 160 592 116" fill="none" stroke={`url(#${u('line')})`} strokeWidth="3.5" strokeLinecap="round" />
        {[
          [372, 268, '#7DD3FC'],
          [440, 226, '#BAE6FD'],
          [478, 192, '#FFFFFF'],
          [534, 168, '#FDE68A'],
          [592, 116, '#FFFFFF'],
        ].map(([x, y, c]) => (
          <g key={`${x}-${y}`}>
            <circle cx={x as number} cy={y as number} r="11" fill="#0B2A6E" stroke="#FFFFFF" strokeOpacity="0.35" />
            <circle cx={x as number} cy={y as number} r="5" fill={c as string} />
          </g>
        ))}
        <text x="366" y="294" fontFamily={MONO} fontSize="9" fill="#9CC8FF">Q1</text>
        <text x="458" y="160" fontFamily={MONO} fontSize="9" fill="#9CC8FF">Q2</text>
        <text x="514" y="190" fontFamily={MONO} fontSize="9" fill="#9CC8FF">Q3</text>
        <text x="582" y="142" fontFamily={MONO} fontSize="9" fill="#FDE68A">Q4</text>
        <circle cx="58" cy="322" r="10" fill="#FFFFFF" fillOpacity="0.18" />
        <circle cx="58" cy="322" r="4.5" fill="#FFE2BC" />
        <text x="76" y="326" fontSize="11.5" fontWeight="600" fill="#FFFFFF" opacity="0.88">SkyFiles · Product</text>
        <text x="596" y="326" textAnchor="end" fontFamily={MONO} fontSize="9.5" fill="#9CC8FF">18 pages</text>
      </g>
    </>
  );
}

function BrandCover({ u }: { u: (k: string) => string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#2BB1F5" />
          <stop offset="0.5" stopColor="#0B7BD8" />
          <stop offset="1" stopColor="#08337F" />
        </linearGradient>
        <linearGradient id={u('wave')} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#FFE3C4" />
          <stop offset="1" stopColor="#FFC594" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="510" cy="96" r="112" fill="#FFF1DB" opacity="0.16" />
      <circle cx="510" cy="96" r="112" fill="none" stroke="#FFF1DB" strokeOpacity="0.28" strokeWidth="2" />
      <circle cx="510" cy="96" r="46" fill="#FFF1DB" />
      <CloudShape x={484} y={216} s={1.08} o={0.96} fill="#FFFFFF" />
      <CloudShape x={556} y={238} s={0.62} o={0.5} fill="#FFFFFF" />
      <path d="M0 300C110 262 210 320 330 300S540 262 640 292V360H0Z" fill={`url(#${u('wave')})`} />
      <path d="M0 322C140 296 260 334 400 320S570 300 640 316V360H0Z" fill="#0A2F72" opacity="0.28" />
      <g fontFamily={FONT}>
        <text x="46" y="68" fontSize="10.5" fontWeight="700" letterSpacing="2.4" fill="#DCEFFF">SKYFILES DESIGN SYSTEM</text>
        <text x="42" y="152" fontSize="50" fontWeight="760" letterSpacing="-1.8" fill="#FFFFFF">Brand</text>
        <text x="42" y="206" fontSize="50" fontWeight="760" letterSpacing="-1.8" fill="#FFFFFF">Guidelines</text>
        <text x="46" y="238" fontSize="12.5" fontWeight="500" fill="#DCEFFF">Version 3.2 · 2026 edition</text>
        <text x="46" y="332" fontSize="11" fontWeight="700" letterSpacing="1.6" fill="#0A2F72">EVERY CLOUD, ONE SKY.</text>
      </g>
    </>
  );
}

function BriefCover({ u, title, seed }: { u: (k: string) => string; title: string; seed: number }) {
  return (
    <>
      <defs>
        <linearGradient id={u('accent')} x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#2563EB" />
          <stop offset="1" stopColor="#38BDF8" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill="#F8FAFD" />
      <rect width="640" height="12" fill={`url(#${u('accent')})`} />
      <circle cx="590" cy="300" r="150" fill="#DBEAFE" opacity="0.7" />
      <g fontFamily={FONT}>
        <text x="48" y="70" fontSize="10.5" fontWeight="700" letterSpacing="2.4" fill="#2563EB">PRODUCT BRIEF · INTERNAL</text>
        {wrap(title, 20, 2).map((l, i) => (
          <text key={i} x="46" y={126 + i * 42} fontSize="36" fontWeight="740" letterSpacing="-1" fill="#0F172A">{l}</text>
        ))}
        <text x="49" y="196" fontSize="13.5" fontWeight="500" fill="#475569">SkyFiles 0.1 — every cloud, one sky.</text>
        <rect x="48" y="224" width="330" height="9" rx="4.5" fill="#DDE6F1" />
        <rect x="48" y="244" width="286" height="9" rx="4.5" fill="#E5ECF4" />
        <rect x="48" y="264" width="308" height="9" rx="4.5" fill="#E5ECF4" />
        <rect x="422" y="96" width="166" height="128" rx="14" fill="#FFFFFF" stroke="#DCE6F2" />
        <rect x="438" y="112" width="62" height="7" rx="3.5" fill="#94A3B8" opacity="0.6" />
        <rect x="438" y="130" width="98" height="16" rx="6" fill="#0F172A" opacity="0.82" />
        <rect x="438" y="158" width="134" height="8" rx="4" fill="#E2E8F0" />
        <rect x="438" y="174" width="110" height="8" rx="4" fill="#E2E8F0" />
        <rect x="438" y="196" width="52" height="16" rx="8" fill="#DBEAFE" />
        <text x="590" y="332" textAnchor="end" fontFamily={MONO} fontSize="9.5" fill="#64748B">SkyFiles · Page {1 + (seed % 3)} of 6</text>
      </g>
    </>
  );
}

function TypeCover() {
  return (
    <>
      <rect width="640" height="360" fill="#F3EEE3" />
      <rect x="0" y="0" width="300" height="360" fill="#14213D" />
      <g fontFamily="Georgia, 'Times New Roman', serif">
        <text x="36" y="238" fontSize="190" fontWeight="700" fill="#F8F1E3">Aa</text>
      </g>
      <g fontFamily={FONT} fill="#F8F1E3">
        <text x="38" y="58" fontSize="10.5" fontWeight="700" letterSpacing="2.4" opacity="0.7">TYPE SPECIMEN</text>
        <text x="38" y="290" fontSize="13" opacity="0.8">Display · Inter / SF Pro / Segoe UI</text>
        <text x="38" y="312" fontSize="11.5" opacity="0.55">0123456789 — Aa Bb Cc</text>
      </g>
      <g fontFamily={FONT} fill="#14213D">
        <text x="336" y="62" fontSize="10.5" fontWeight="700" letterSpacing="2.2" fill="#0B84E8">SCALE &amp; RHYTHM</text>
        <text x="334" y="122" fontSize="40" fontWeight="720" letterSpacing="-1.2">Display 40</text>
        <text x="334" y="168" fontSize="26" fontWeight="640" letterSpacing="-0.5">Headline 26</text>
        <text x="334" y="204" fontSize="17" fontWeight="600">Title 17 — calm by default</text>
        <text x="334" y="232" fontSize="13.5" fill="#475569">Body 13.5 — every cloud, one sky. File content stays calm and readable while chrome floats above it.</text>
        <text x="334" y="272" fontSize="11" fontWeight="600" letterSpacing="1.2" fill="#64748B">CAPTION · 11 / 600</text>
        <g>
          <circle cx="346" cy="310" r="10" fill="#0EA5E9" />
          <circle cx="372" cy="310" r="10" fill="#0C4A6E" />
          <circle cx="398" cy="310" r="10" fill="#FDBA74" />
          <circle cx="424" cy="310" r="10" fill="#14213D" />
        </g>
        <text x="590" y="314" textAnchor="end" fontFamily={MONO} fontSize="9.5" fill="#64748B">14 pages</text>
      </g>
    </>
  );
}

function DocArt({
  u,
  preset,
  title,
  name,
  seed,
  pages,
}: {
  u: (k: string) => string;
  preset?: string;
  title: string;
  name: string;
  seed: number;
  pages?: number;
}) {
  if (preset === 'roadmap') return <RoadmapCover u={u} />;
  if (preset === 'brand-cover') return <BrandCover u={u} />;
  if (preset === 'type-cover') return <TypeCover />;
  if (preset === 'brief') return <BriefCover u={u} title={title} seed={seed} />;
  return <GenericDocCover u={u} title={title || titleOf(name)} pages={pages} seed={seed} />;
}

/* ------------------------------------------------------------------ */
/* Spreadsheets                                                        */
/* ------------------------------------------------------------------ */

const SHEETS: Record<string, { header: string; soft: string; rows: string[][]; label: string }> = {
  budget: {
    header: '#2563EB',
    soft: '#EAF2FF',
    label: 'budget-2026.xlsx',
    rows: [
      ['Category', 'Q1', 'Q2', 'Q3', 'Q4'],
      ['Revenue', '128k', '142k', '156k', '171k'],
      ['Cloud', '12k', '13k', '14k', '15k'],
      ['Payroll', '64k', '66k', '68k', '71k'],
      ['Tooling', '4.2k', '4.8k', '5.1k', '5.4k'],
      ['Total', '83k', '88k', '92k', '97k'],
    ],
  },
  expense: {
    header: '#107C41',
    soft: '#E8F6EE',
    label: 'Expense Report Q4',
    rows: [
      ['Item', 'Oct', 'Nov', 'Dec', 'Total'],
      ['Flights', '820', '640', '1,120', '2,580'],
      ['Hotels', '1,240', '980', '1,560', '3,780'],
      ['Meals', '310', '265', '402', '977'],
      ['Transit', '96', '88', '142', '326'],
      ['Total', '2,466', '1,973', '3,224', '7,663'],
    ],
  },
  csv: {
    header: '#0D9488',
    soft: '#E6F6F4',
    label: 'backup-catalog.csv',
    rows: [
      ['asset', 'type', 'size'],
      ['2025-raw-footage', 'archive', '12.8 GB'],
      ['brand-film', 'video', '4.2 GB'],
      ['hero-banner-print', 'image', '182 MB'],
      ['asset-licenses', 'pdf', '640 KB'],
      ['backup-catalog', 'csv', '2.4 MB'],
    ],
  },
  xlsx: {
    header: '#107C41',
    soft: '#E8F6EE',
    label: 'sheet.xlsx',
    rows: [
      ['Item', 'Owner', 'Status', 'Due'],
      ['Kickoff', 'Alex', 'Done', 'Mar 4'],
      ['Assets', 'Rin', 'In review', 'Mar 8'],
      ['Build', 'Sam', 'In progress', 'Mar 15'],
      ['Launch', 'Team', 'Planned', 'Mar 22'],
      ['Retro', 'Alex', 'Planned', 'Mar 29'],
    ],
  },
};

function SheetArt({ preset, name, seed }: { preset?: string; name: string; seed: number }) {
  // choose a plausible data set for uploads named like "budget" / "expense"
  const key = !preset || !SHEETS[preset] ? (/expens/i.test(name) ? 'expense' : /budget|financ/i.test(name) ? 'budget' : 'xlsx') : preset;
  const s = SHEETS[key];
  const colX = [44, 168, 262, 356, 450, 544];
  const colW = 94;
  const gridTop = 108;
  const rowH = 32;
  return (
    <>
      <rect width="640" height="360" fill="#EEF3F9" />
      <rect x="22" y="18" width="596" height="346" rx="12" fill="#FFFFFF" />
      <rect x="22" y="18" width="596" height="44" rx="12" fill="#F1F5FA" />
      <rect x="22" y="50" width="596" height="12" fill="#F1F5FA" />
      <circle cx="42" cy="40" r="5" fill="#FB7185" />
      <circle cx="58" cy="40" r="5" fill="#FBBF24" />
      <circle cx="74" cy="40" r="5" fill="#34D399" />
      <rect x="96" y="32" width="150" height="17" rx="8.5" fill="#FFFFFF" stroke="#DCE6F2" />
      <text x="108" y="44" fontFamily={FONT} fontSize="9.5" fontWeight="600" fill="#475569">{name.length > 22 ? `${name.slice(0, 21)}…` : name}</text>
      {/* formula bar */}
      <rect x="22" y="62" width="596" height="28" fill="#FFFFFF" />
      <rect x="34" y="69" width="52" height="14" rx="4" fill="#F1F5FA" stroke="#E2E8F0" />
      <text x="60" y="79" textAnchor="middle" fontFamily={MONO} fontSize="8.5" fill="#64748B">B2</text>
      <text x="100" y="80" fontFamily={MONO} fontSize="9" fill="#64748B">fx</text>
      <line x1="22" y1="90" x2="618" y2="90" stroke="#E2E8F0" />
      {/* column letters */}
      <rect x="34" y="92" width="26" height="18" fill="#F8FAFC" />
      {colX.map((x, i) => (
        <g key={x}>
          <rect x={i === 0 ? 60 : x - 14} y="92" width={i === 0 ? 94 : colW} height="18" fill="#F8FAFC" />
          <text x={(i === 0 ? 60 : x - 14) + (i === 0 ? 47 : colW / 2)} y="105" textAnchor="middle" fontFamily={FONT} fontSize="8.5" fontWeight="600" fill="#94A3B8">
            {String.fromCharCode(65 + i)}
          </text>
        </g>
      ))}
      {s.rows.map((row, r) => {
        const y = gridTop + r * rowH;
        const isHead = r === 0;
        const isTotal = r === s.rows.length - 1 && !isHead;
        return (
          <g key={r}>
            {isHead ? <rect x="34" y={y} width="570" height={rowH} fill={s.header} /> : isTotal ? <rect x="34" y={y} width="570" height={rowH} fill={s.soft} /> : r % 2 === 0 ? <rect x="34" y={y} width="570" height={rowH} fill="#FBFCFE" /> : null}
            <text x="47" y={y + 20} fontFamily={MONO} fontSize="8.5" fill="#94A3B8">{r + 1}</text>
            {row.map((cell, c) => {
              const x = c === 0 ? 60 : colX[c] - 14;
              const w = c === 0 ? 114 : colW;
              const align = c === 0 || key === 'csv' ? 'start' : 'end';
              const tx = align === 'start' ? x + 10 : x + w - 10;
              return (
                <g key={c}>
                  <rect x={x} y={y} width={w} height={rowH} fill="none" stroke={isHead ? '#FFFFFF' : '#E7EDF4'} strokeOpacity={isHead ? 0.16 : 1} strokeWidth="1" />
                  <text
                    x={tx}
                    y={y + 20}
                    textAnchor={align}
                    fontFamily={key === 'csv' && !isHead ? MONO : FONT}
                    fontSize={key === 'csv' && !isHead ? 8.6 : 9.6}
                    fontWeight={isHead || isTotal || c === 0 ? 700 : 500}
                    fill={isHead ? '#FFFFFF' : isTotal ? s.header : c === 0 ? '#1E293B' : '#475569'}
                  >
                    {key === 'csv' && !isHead && cell.length > 14 ? `${cell.slice(0, 13)}…` : cell}
                  </text>
                </g>
              );
            })}
          </g>
        );
      })}
      <text x="596" y="340" textAnchor="end" fontFamily={MONO} fontSize="8.5" fill="#94A3B8">seeded {seed % 7 + 1} · local 720p</text>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Text, code, design, archive, audio, folder, generic                 */
/* ------------------------------------------------------------------ */

interface PaperLine {
  t: string;
  kind: 'h' | 'b' | 'p';
}

function buildPaperLines(text: string, mono: boolean): PaperLine[] {
  const raw = (text || 'No text preview is available for this file yet.\nOpen it to read the full contents.').split('\n');
  const lines: PaperLine[] = [];
  for (const line of raw) {
    if (!line.trim()) continue;
    if (lines.length >= 12) break;
    let kind: PaperLine['kind'] = 'p';
    let content = line.trimEnd();
    const heading = /^(#{1,3})\s+(.*)$/.exec(line);
    if (heading) {
      kind = 'h';
      content = heading[2];
    } else if (/^\s*[-*•]\s+/.test(line)) {
      kind = 'b';
      content = `• ${line.replace(/^\s*[-*•]\s+/, '')}`;
    } else if (/^\s*\d+\.\s+/.test(line)) {
      kind = 'b';
      content = line.trim();
    }
    const max = kind === 'h' ? 42 : mono ? 68 : 66;
    const wrapped = wrap(content, max, kind === 'h' ? 2 : 2);
    for (const w of wrapped) {
      if (lines.length >= 12) break;
      lines.push({ t: w, kind });
    }
  }
  return lines;
}

function PaperArt({ u, text, mono, label }: { u: (k: string) => string; text: string; mono: boolean; label: string }) {
  const lines = buildPaperLines(text, mono);
  let y = 76;
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#EEF3F9" />
          <stop offset="1" stopColor="#DDE7F2" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <rect x="30" y="22" width="580" height="360" rx="12" fill="#0F172A" opacity="0.08" />
      <rect x="26" y="18" width="580" height="360" rx="12" fill="#FFFFFF" />
      <rect x="26" y="18" width="580" height="6" fill={mono ? '#0D9488' : '#64748B'} />
      <text x="590" y="48" textAnchor="end" fontFamily={MONO} fontSize="9" fill="#94A3B8">{label}</text>
      {lines.map((l, i) => {
        const common = {
          x: l.kind === 'b' ? 62 : 52,
          y,
          fontFamily: mono ? MONO : FONT,
          fontSize: l.kind === 'h' ? 17 : mono ? 10.2 : 11.4,
          fontWeight: l.kind === 'h' ? 700 : 500,
          fill: l.kind === 'h' ? '#0F172A' : l.kind === 'b' ? '#334155' : '#526174',
          letterSpacing: l.kind === 'h' ? -0.2 : 0,
        };
        y += l.kind === 'h' ? 25 : mono ? 17.5 : 18.5;
        return (
          <text key={i} {...common}>
            {l.t}
          </text>
        );
      })}
    </>
  );
}

function highlightCode(line: string, keyPrefix: string): ReactNode[] {
  const out: ReactNode[] = [];
  const trimmed = line.trimStart();
  if (trimmed.startsWith('//') || trimmed.startsWith('#') || trimmed.startsWith('/*')) {
    return [<tspan key={`${keyPrefix}-c`} fill="#64748B">{line}</tspan>];
  }
  const re =
    /("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`(?:[^`\\]|\\.)*`)|\b(const|let|var|function|return|if|else|for|while|import|export|from|new|true|false|null|undefined|window|document|type|interface)\b|\b(\d+(?:\.\d+)?(?:k|px|rem|%|s|ms)?)\b|([{}()[\]:,;])/g;
  let last = 0;
  let m: RegExpExecArray | null;
  let i = 0;
  while ((m = re.exec(line)) !== null) {
    if (m.index > last) out.push(<tspan key={`${keyPrefix}-t${i++}`}>{line.slice(last, m.index)}</tspan>);
    const color = m[1] ? '#FCD34D' : m[2] ? '#7DD3FC' : m[3] ? '#86EFAC' : '#8CA0BA';
    out.push(
      <tspan key={`${keyPrefix}-m${i++}`} fill={color}>
        {m[0]}
      </tspan>,
    );
    last = m.index + m[0].length;
  }
  if (last < line.length) out.push(<tspan key={`${keyPrefix}-t${i++}`}>{line.slice(last)}</tspan>);
  return out;
}

const SAMPLE_CODE = `const root = document.querySelector('.hero');
const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');

window.addEventListener('scroll', () => {
  const y = window.scrollY;
  const offset = reduceMotion.matches ? 0 : y * 0.08;
  root.style.setProperty('--parallax', \`\${offset}px\`);
}, { passive: true });`;

function CodeArt({ u, text, name }: { u: (k: string) => string; text?: string; name: string }) {
  const raw = (text || SAMPLE_CODE).split('\n').slice(0, 20);
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#0A1120" />
          <stop offset="0.6" stopColor="#0D1A30" />
          <stop offset="1" stopColor="#10233F" />
        </linearGradient>
        <radialGradient id={u('glow')} cx="1" cy="0" r="1">
          <stop offset="0" stopColor="#38BDF8" stopOpacity="0.24" />
          <stop offset="1" stopColor="#38BDF8" stopOpacity="0" />
        </radialGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <rect width="640" height="360" fill={`url(#${u('glow')})`} />
      <rect width="640" height="36" fill="#FFFFFF" fillOpacity="0.045" />
      <circle cx="24" cy="18" r="4.5" fill="#FB7185" />
      <circle cx="39" cy="18" r="4.5" fill="#FBBF24" />
      <circle cx="54" cy="18" r="4.5" fill="#34D399" />
      <text x="616" y="22" textAnchor="end" fontFamily={MONO} fontSize="9.5" fill="#8CA0BA">{name.length > 34 ? `${name.slice(0, 33)}…` : name}</text>
      <line x1="0" y1="36" x2="640" y2="36" stroke="#FFFFFF" strokeOpacity="0.06" />
      {raw.map((line, i) => {
        const text = line.length > 62 ? `${line.slice(0, 61)}…` : line;
        return (
          <g key={i} fontFamily={MONO} fontSize="9.9">
            <text x="24" y={58 + i * 15.6} textAnchor="end" fill="#3F5270">{i + 1}</text>
            <text x="42" y={58 + i * 15.6} fill="#CBD5E1">
              {highlightCode(text, `l${i}`)}
            </text>
          </g>
        );
      })}
    </>
  );
}

function DesignArt({ u, preset, seed }: { u: (k: string) => string; preset?: string; seed: number }) {
  if (preset === 'logo') {
    return (
      <>
        <defs>
          <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#E9F4FF" />
            <stop offset="0.6" stopColor="#CFE4FA" />
            <stop offset="1" stopColor="#FCE4CE" />
          </linearGradient>
          <linearGradient id={u('mark')} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#42C3FF" />
            <stop offset="1" stopColor="#1656D6" />
          </linearGradient>
        </defs>
        <rect width="640" height="360" fill={`url(#${u('bg')})`} />
        <circle cx="90" cy="70" r="150" fill="#FFFFFF" opacity="0.4" />
        <circle cx="570" cy="310" r="160" fill="#FDBA74" opacity="0.28" />
        <rect x="236" y="56" width="168" height="168" rx="42" fill="#0F172A" opacity="0.14" transform="translate(8 12)" />
        <rect x="236" y="56" width="168" height="168" rx="42" fill={`url(#${u('mark')})`} />
        <rect x="237.5" y="57.5" width="165" height="165" rx="40.5" fill="none" stroke="#FFFFFF" strokeOpacity="0.35" strokeWidth="2" />
        <circle cx="358" cy="108" r="15" fill="#FFE7C4" />
        <path d="M290 178C272 178 260 163 264 146C268 129 286 120 300 126C305 102 337 86 360 100C384 114 384 142 372 150C388 154 394 172 382 182H296Z" fill="#FFFFFF" />
        <text x="320" y="262" textAnchor="middle" fontFamily={FONT} fontSize="14" fontWeight="700" fill="#0F2A5C">SkyFiles mark</text>
        <text x="320" y="282" textAnchor="middle" fontFamily={MONO} fontSize="9.5" fill="#3D5A8C">logo-mark.svg · scalable</text>
      </>
    );
  }
  if (preset === 'logo-draft') {
    return <LogoDraftArt u={u} />;
  }
  const shapes = seed % 3;
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#F3F7FC" />
          <stop offset="1" stopColor="#DEE9F6" />
        </linearGradient>
        <linearGradient id={u('c1')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#38BDF8" />
          <stop offset="1" stopColor="#1D5FD8" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="250" cy="176" r="104" fill={`url(#${u('c1')})`} />
      <circle cx="250" cy="176" r="60" fill="#F3F7FC" opacity={shapes === 0 ? 0.92 : 0.25} />
      <path d="M406 84 500 240H312Z" fill="#F59E0B" />
      <path d="M420 118 470 206H370Z" fill="#FDE9C8" opacity="0.85" />
      <rect x="440" y="196" width="132" height="72" rx="22" fill="#0D9488" transform="rotate(-8 506 232)" />
      <path d="M60 286C120 250 168 310 226 280S320 262 372 280" fill="none" stroke="#0F172A" strokeWidth="10" strokeLinecap="round" />
      <g fontFamily={MONO} fontSize="9.5" fill="#64748B">
        <text x="44" y="48">artboard · 1600 × 900</text>
        <text x="596" y="336" textAnchor="end">vector composition</text>
      </g>
    </>
  );
}

function ArchiveArt({ u, preset, name, seed }: { u: (k: string) => string; preset?: string; name: string; seed: number }) {
  const colorA = preset === 'dmg' ? '#1E293B' : seed % 2 === 0 ? '#7C3A0B' : '#3F3F46';
  const colorB = preset === 'dmg' ? '#475569' : seed % 2 === 0 ? '#D97706' : '#71717A';
  const big = preset === 'dmg' ? 'DMG' : 'ZIP';
  const sub = preset === 'dmg' ? 'Disk image' : 'Compressed archive';
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor={colorA} />
          <stop offset="1" stopColor={colorB} />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="560" cy="50" r="160" fill="#FFFFFF" opacity="0.07" />
      <circle cx="80" cy="330" r="140" fill="#000000" opacity="0.12" />
      <g fontFamily={FONT} fill="#FFFFFF">
        <text x="46" y="72" fontSize="10.5" fontWeight="700" letterSpacing="2.4" opacity="0.66">SKYFILES ARCHIVE</text>
        <text x="40" y="192" fontSize="92" fontWeight="800" letterSpacing="-3">{big}</text>
        <text x="46" y="228" fontSize="14" fontWeight="500" opacity="0.82">{sub}</text>
        <text x="46" y="316" fontFamily={MONO} fontSize="10" opacity="0.62">{name.length > 30 ? `${name.slice(0, 29)}…` : name}</text>
      </g>
      <g transform="rotate(6 492 180)">
        <rect x="424" y="76" width="136" height="204" rx="18" fill="#FFFFFF" opacity="0.16" />
        <rect x="424" y="76" width="136" height="204" rx="18" fill="none" stroke="#FFFFFF" strokeOpacity="0.4" strokeWidth="2" />
        <line x1="492" y1="96" x2="492" y2="262" stroke="#FFFFFF" strokeWidth="3" strokeDasharray="8 7" opacity="0.8" />
        {Array.from({ length: 11 }).map((_, i) => (
          <rect key={i} x={i % 2 === 0 ? 482 : 492} y={100 + i * 14} width="10" height="6" rx="2" fill="#FFFFFF" opacity="0.75" />
        ))}
        <rect x="478" y="84" width="28" height="18" rx="6" fill="#FFFFFF" />
        <circle cx="492" cy="112" r="9" fill="none" stroke="#FFFFFF" strokeWidth="4" />
      </g>
    </>
  );
}

function AudioArt({ u, seed, name }: { u: (k: string) => string; seed: number; name: string }) {
  const bars: ReactNode[] = [];
  for (let i = 0; i < 44; i += 1) {
    const h = 14 + Math.abs(Math.sin((i + (seed % 17)) * 0.62) * Math.cos(i * 0.21)) * 92;
    bars.push(<rect key={i} x={60 + i * 12} y={196 - h / 2} width="6" height={h} rx="3" fill="#FFFFFF" opacity={0.35 + (i % 5) * 0.13} />);
  }
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#0B3B5E" />
          <stop offset="1" stopColor="#0EA5E9" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="560" cy="50" r="170" fill="#7DD3FC" opacity="0.16" />
      {bars}
      <g fontFamily={FONT} fill="#FFFFFF">
        <text x="46" y="72" fontSize="10.5" fontWeight="700" letterSpacing="2.4" opacity="0.7">AUDIO · LOCAL PREVIEW</text>
        <text x="44" y="316" fontSize="15" fontWeight="600">{name.length > 34 ? `${name.slice(0, 33)}…` : name}</text>
      </g>
    </>
  );
}

function FolderArt({ u, color, seed }: { u: (k: string) => string; color: string; seed: number }) {
  const light = mix(color, '#FFFFFF', 0.86);
  const mid = mix(color, '#FFFFFF', 0.55);
  const deep = mix(color, '#0B1220', 0.12);
  const tilt = (seed % 3) - 1;
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor={light} />
          <stop offset="1" stopColor={mix(color, '#FFFFFF', 0.68)} />
        </linearGradient>
        <linearGradient id={u('front')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor={mix(color, '#FFFFFF', 0.22)} />
          <stop offset="1" stopColor={color} />
        </linearGradient>
        <linearGradient id={u('back')} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor={mid} />
          <stop offset="1" stopColor={deep} />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx={540 - (seed % 4) * 30} cy="52" r="130" fill="#FFFFFF" opacity="0.35" />
      <circle cx="70" cy="320" r="120" fill={color} opacity="0.1" />
      <g transform={`rotate(${tilt * 1.6} 320 190)`}>
        <ellipse cx="320" cy="292" rx="150" ry="14" fill={deep} opacity="0.18" />
        {/* papers peeking out */}
        <rect x="226" y="112" width="180" height="120" rx="12" fill="#FFFFFF" opacity="0.92" transform="rotate(-5 316 172)" />
        <rect x="244" y="110" width="176" height="120" rx="12" fill="#F8FAFC" transform="rotate(3 332 170)" />
        <path d="M262 138H372M262 156H350M262 174H360" stroke="#CBD5E1" strokeWidth="6" strokeLinecap="round" />
        {/* back */}
        <path d="M188 140a18 18 0 0 1 18-18h66l20 22h142a18 18 0 0 1 18 18v112a18 18 0 0 1-18 18H206a18 18 0 0 1-18-18z" fill={`url(#${u('back')})`} />
        {/* front */}
        <rect x="188" y="158" width="264" height="142" rx="18" fill={`url(#${u('front')})`} />
        <rect x="189" y="159" width="262" height="140" rx="17" fill="none" stroke="#FFFFFF" strokeOpacity="0.4" strokeWidth="2" />
        <path d="M206 178C254 168 388 168 434 176" fill="none" stroke="#FFFFFF" strokeOpacity="0.35" strokeWidth="3" strokeLinecap="round" />
        <circle cx="404" cy="232" r="14" fill="#FFFFFF" opacity="0.22" />
      </g>
    </>
  );
}

function GenericArt({ u, label }: { u: (k: string) => string; label: string }) {
  return (
    <>
      <defs>
        <linearGradient id={u('bg')} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#E9EFF7" />
          <stop offset="1" stopColor="#D7E2EF" />
        </linearGradient>
      </defs>
      <rect width="640" height="360" fill={`url(#${u('bg')})`} />
      <circle cx="540" cy="60" r="130" fill="#FFFFFF" opacity="0.5" />
      <g transform="translate(250 66)">
        <path d="M0 20A20 20 0 0 1 20 0h92l48 48v166a20 20 0 0 1-20 20H20A20 20 0 0 1 0 214Z" fill="#FFFFFF" />
        <path d="M112 0l48 48h-36a12 12 0 0 1-12-12z" fill="#C7D5E6" />
        <path d="M36 104H124M36 132H136M36 160H104" stroke="#CBD5E1" strokeWidth="9" strokeLinecap="round" />
      </g>
      <text x="320" y="322" textAnchor="middle" fontFamily={FONT} fontSize="13" fontWeight="600" fill="#64748B">{label}</text>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Public component                                                    */
/* ------------------------------------------------------------------ */

function isArt(value: string): value is PreviewArt {
  return ['image', 'video', 'document', 'spreadsheet', 'slides', 'text', 'code', 'design', 'archive', 'audio', 'folder', 'none'].includes(value);
}

export function Thumbnail({ file, className }: { file: RemoteFile; className?: string }) {
  const uid = useId().replace(/:/g, '');
  const u = (k: string) => `${uid}-${k}`;
  const [bitmapLoaded, setBitmapLoaded] = useState(false);
  useEffect(() => {
    setBitmapLoaded(false);
  }, [file.thumbnailUrl]);

  if (file.thumbnailUrl) {
    return (
      <div className={cx('thumb', 'thumb--bitmap', className, bitmapLoaded && 'is-loaded')} aria-hidden="true">
        <img
          src={file.thumbnailUrl}
          alt=""
          draggable={false}
          loading="lazy"
          onLoad={() => setBitmapLoaded(true)}
        />
      </div>
    );
  }

  const seed = seedFrom(file.name);
  const artCandidate = file.isDir ? 'folder' : file.preview?.art ?? 'none';
  const art: PreviewArt = isArt(artCandidate) ? artCandidate : 'none';
  const preset = file.preview?.preset;
  const name = file.name;
  const title = titleOf(name);

  let body: ReactNode;
  switch (art) {
    case 'folder':
      body = <FolderArt u={u} color={providerColor(file.provider)} seed={seed} />;
      break;
    case 'image':
      switch (preset) {
        case 'sky-hero':
          body = <SkyHeroArt u={u} />;
          break;
        case 'team':
          body = <TeamArt u={u} />;
          break;
        case 'sunrise':
          body = <SunriseArt u={u} />;
          break;
        case 'workspace':
          body = <WorkspaceArt u={u} />;
          break;
        case 'mountain':
          body = <MountainArt u={u} />;
          break;
        case 'harbor':
          body = <DinnerArt u={u} />;
          break;
        case 'aurora':
          body = <AuroraArt u={u} />;
          break;
        case 'ui-shot':
          body = <UiShotArt u={u} />;
          break;
        case 'logo-draft':
          body = <LogoDraftArt u={u} />;
          break;
        default:
          body = <ScenicArt u={u} seed={seed} />;
      }
      break;
    case 'video':
      body = <VideoPoster u={u} preset={preset} seed={seed} />;
      break;
    case 'document':
      body = (
        <DocArt
          u={u}
          preset={preset}
          title={title}
          name={name}
          seed={seed}
          pages={file.preview?.pages}
        />
      );
      break;
    case 'spreadsheet':
      body = <SheetArt preset={preset} name={name} seed={seed} />;
      break;
    case 'text': {
      const paperLabel = `${extOf(name) || 'TEXT'} · LOCAL PREVIEW`;
      body = <PaperArt u={u} text={file.preview?.text ?? ''} mono={false} label={paperLabel} />;
      break;
    }
    case 'code':
      body = <CodeArt u={u} text={file.preview?.text} name={name} />;
      break;
    case 'design':
      body = <DesignArt u={u} preset={preset} seed={seed} />;
      break;
    case 'archive':
      body = <ArchiveArt u={u} preset={preset} name={name} seed={seed} />;
      break;
    case 'audio':
      body = <AudioArt u={u} seed={seed} name={name} />;
      break;
    default:
      body = <GenericArt u={u} label={extOf(name) || 'File'} />;
  }

  return (
    <div className={cx('thumb', `thumb--${art}`, className)} aria-hidden="true">
      <svg viewBox="0 0 640 360" preserveAspectRatio="xMidYMid slice" role="presentation" focusable="false">
        {body}
      </svg>
    </div>
  );
}
