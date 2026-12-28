import { InfoIcon } from 'lucide-react';
import type React from 'react';
import { useId } from 'react';
import { cn } from '../../lib/cn';

export interface HelpTooltipProps {
  label: string;
  content: React.ReactNode;
  className?: string;
}

/**
 * Keyboard-accessible progressive-disclosure help button and hover/focus tooltip.
 */
export const HelpTooltip: React.FC<HelpTooltipProps> = ({ label, content, className }) => {
  const tooltipId = useId();

  return (
    <span className={cn('tooltip-wrapper', className)}>
      <button
        type="button"
        aria-label={label}
        aria-describedby={tooltipId}
        className="inline-flex items-center justify-center rounded text-slate-400 hover:text-slate-200 focus-visible:text-sky-400 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-sky-400 cursor-pointer p-0.5"
      >
        <InfoIcon />
      </button>
      <span id={tooltipId} role="tooltip" className="tooltip-box">
        {content}
      </span>
    </span>
  );
};
