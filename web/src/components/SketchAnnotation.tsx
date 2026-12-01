import { type ReactNode, useEffect, useRef } from 'react';
import { annotate } from 'rough-notation';
import type { RoughAnnotationType } from 'rough-notation/lib/model';
import { cn } from '../lib/cn';
import { prefersReducedMotion } from '../lib/motion';

export interface SketchAnnotationProps {
  children: ReactNode;
  type: RoughAnnotationType;
  color: string;
  strokeWidth?: number;
  padding?: number | [number, number] | [number, number, number, number];
  animationDuration?: number;
  className?: string;
}

export function SketchAnnotation({
  children,
  type,
  color,
  strokeWidth,
  padding,
  animationDuration = 600,
  className,
}: SketchAnnotationProps) {
  const ref = useRef<HTMLSpanElement | null>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;

    const annotation = annotate(el, {
      type,
      color,
      strokeWidth,
      padding,
      animate: !prefersReducedMotion(),
      animationDuration,
    });

    let cancelled = false;
    annotation.show();

    if (typeof document !== 'undefined' && document.fonts?.ready) {
      void document.fonts.ready.then(() => {
        if (!cancelled) {
          annotation.hide();
          annotation.show();
        }
      });
    }

    return () => {
      cancelled = true;
      annotation.remove();
    };
  }, [type, color, strokeWidth, padding, animationDuration]);

  return (
    <span ref={ref} className={cn('inline-block', className)}>
      {children}
    </span>
  );
}
