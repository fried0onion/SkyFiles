import { useLayoutEffect, useRef, useState, type CSSProperties } from 'react';

/**
 * Sliding segment pill measurement (tab-pill-glide pattern).
 *
 * Usage: put `ref` on the seg-control container, render
 * `<span className="seg-pill" style={pillStyle} />` as its first child,
 * mark every segment button with `data-seg`, and add `seg-has-pill` to
 * the container class. The pill glides to the active segment; width is
 * transitioned slightly later than transform so the leading edge moves
 * first and the trailing edge catches up (see .seg-pill in tokens.css).
 */
export function useSegPill(activeIndex: number) {
  const ref = useRef<HTMLDivElement>(null);
  const [pill, setPill] = useState<{ x: number; w: number; ready: boolean }>({
    x: 0,
    w: 0,
    ready: false,
  });

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const btn = el.querySelectorAll<HTMLElement>('[data-seg]')[activeIndex];
      if (!btn) return;
      setPill({ x: btn.offsetLeft, w: btn.offsetWidth, ready: true });
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [activeIndex]);

  const pillStyle: CSSProperties = {
    transform: `translateX(${pill.x}px)`,
    width: pill.w,
    opacity: pill.ready ? 1 : 0,
  };
  return { ref, pillStyle };
}
