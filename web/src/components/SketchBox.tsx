import { type ReactNode, useEffect, useRef } from 'react';
import rough from 'roughjs';
import { cn } from '../lib/cn';

export interface SketchBoxProps {
  children: ReactNode;
  as?: 'div' | 'span';
  className?: string;
  contentClassName?: string;
  stroke?: string;
  fill?: string;
  strokeWidth?: number;
  roughness?: number;
  bowing?: number;
  seed?: number;
  radius?: number;
  padding?: number;
}

function roundedRectPath(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.min(r, w / 2, h / 2);
  return [
    `M ${x + rr} ${y}`,
    `L ${x + w - rr} ${y}`,
    `Q ${x + w} ${y} ${x + w} ${y + rr}`,
    `L ${x + w} ${y + h - rr}`,
    `Q ${x + w} ${y + h} ${x + w - rr} ${y + h}`,
    `L ${x + rr} ${y + h}`,
    `Q ${x} ${y + h} ${x} ${y + h - rr}`,
    `L ${x} ${y + rr}`,
    `Q ${x} ${y} ${x + rr} ${y}`,
    'Z',
  ].join(' ');
}

export function SketchBox({
  children,
  as = 'div',
  className,
  contentClassName,
  stroke = '#1D1D1F',
  fill,
  strokeWidth = 1.6,
  roughness = 1.2,
  bowing = 1.1,
  seed = 42,
  radius = 16,
  padding = 4,
}: SketchBoxProps) {
  const containerRef = useRef<HTMLDivElement & HTMLSpanElement>(null);
  const svgRef = useRef<SVGSVGElement | null>(null);

  useEffect(() => {
    const el = containerRef.current;
    const svg = svgRef.current;
    if (!el || !svg) return;

    const draw = () => {
      const rect = el.getBoundingClientRect();
      const width = Math.round(rect.width);
      const height = Math.round(rect.height);

      while (svg.firstChild) {
        svg.removeChild(svg.firstChild);
      }

      if (width <= padding * 2 + 2 || height <= padding * 2 + 2) {
        return;
      }

      svg.setAttribute('viewBox', `0 0 ${width} ${height}`);

      const rc = rough.svg(svg);
      const path = roundedRectPath(
        padding,
        padding,
        width - padding * 2,
        height - padding * 2,
        radius
      );

      if (fill && fill !== 'none' && fill !== 'transparent') {
        const bg = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        bg.setAttribute('d', path);
        bg.setAttribute('fill', fill);
        svg.appendChild(bg);
      }

      const sketchNode = rc.path(path, {
        stroke,
        strokeWidth,
        roughness,
        bowing,
        seed,
        disableMultiStroke: false,
      });
      svg.appendChild(sketchNode);
    };

    draw();

    if (typeof ResizeObserver === 'undefined') {
      return;
    }

    const observer = new ResizeObserver(() => {
      draw();
    });
    observer.observe(el);

    return () => {
      observer.disconnect();
    };
  }, [stroke, fill, strokeWidth, roughness, bowing, seed, radius, padding]);

  const Wrapper = as;

  return (
    <Wrapper ref={containerRef} className={cn('relative', as === 'span' && 'block', className)}>
      <svg
        ref={svgRef}
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 h-full w-full overflow-visible"
      />
      <Wrapper className={cn('relative z-10', as === 'span' && 'block', contentClassName)}>
        {children}
      </Wrapper>
    </Wrapper>
  );
}
