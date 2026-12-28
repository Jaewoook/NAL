import type React from 'react';
import { cn } from '../../lib/cn';

export interface IconProps extends React.SVGProps<SVGSVGElement> {
  spin?: boolean;
}

export const RefreshIcon: React.FC<IconProps> = ({ spin = false, className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.75"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', spin && 'animate-spin', className)}
    {...props}
  >
    <path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9" />
    <path d="M13.5 2.75v2.75h-2.75" />
  </svg>
);

export const AlertTriangleIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({
  className,
  ...props
}) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.75"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', className)}
    {...props}
  >
    <path d="M7.13 2.5a1 1 0 0 1 1.74 0l5.2 9a1 1 0 0 1-.87 1.5H2.8a1 1 0 0 1-.87-1.5l5.2-9Z" />
    <path d="M8 6v3" />
    <path d="M8 11.25h.01" />
  </svg>
);

export const InfoIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.6"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', className)}
    {...props}
  >
    <circle cx="8" cy="8" r="6" />
    <path d="M8 7.25v3.5" />
    <path d="M8 5h.01" />
  </svg>
);

export const CheckIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.9"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', className)}
    {...props}
  >
    <path d="M3.25 8.25 6.5 11.5l6.25-6.5" />
  </svg>
);

export const ExternalLinkIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({
  className,
  ...props
}) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.75"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.25 h-3.25 shrink-0', className)}
    {...props}
  >
    <path d="M6.5 3.5h6v6" />
    <path d="M12.5 3.5 5.5 10.5" />
    <path d="M10.5 9.5v3h-7v-7h3" />
  </svg>
);

export const ChevronRightIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({
  className,
  ...props
}) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.8"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3 h-3 shrink-0 transition-transform', className)}
    {...props}
  >
    <path d="m6 3.75 4.25 4.25L6 12.25" />
  </svg>
);

export const SettingsIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.6"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', className)}
    {...props}
  >
    <circle cx="8" cy="8" r="2.25" />
    <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.58 3.58l1.06 1.06M11.36 11.36l1.06 1.06M12.42 3.58l-1.06 1.06M4.64 11.36 3.58 12.42" />
  </svg>
);

export const DownloadIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.75"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.5 h-3.5 shrink-0', className)}
    {...props}
  >
    <path d="M8 2.5v7.5" />
    <path d="m5.25 7.5 2.75 2.75 2.75-2.75" />
    <path d="M2.75 12.75h10.5" />
  </svg>
);

export const LockIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.7"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.75 h-3.75 shrink-0', className)}
    {...props}
  >
    <rect x="3.25" y="7.25" width="9.5" height="6.25" rx="1.5" />
    <path d="M5.25 7.25V5a2.75 2.75 0 0 1 5.5 0v2.25" />
  </svg>
);

export const KeyIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.7"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.75 h-3.75 shrink-0', className)}
    {...props}
  >
    <circle cx="5.5" cy="8.5" r="2.75" />
    <path d="M8.1 7.6 13.5 3.5" />
    <path d="m11.5 5 1.5 1.5" />
  </svg>
);

export const ChevronDownIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({
  className,
  ...props
}) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.8"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3 h-3 shrink-0', className)}
    {...props}
  >
    <path d="m3.75 6 4.25 4.25L12.25 6" />
  </svg>
);

export const GridIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.6"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.75 h-3.75 shrink-0', className)}
    {...props}
  >
    <rect x="2.5" y="2.5" width="4.5" height="4.5" rx="0.75" />
    <rect x="9" y="2.5" width="4.5" height="4.5" rx="0.75" />
    <rect x="2.5" y="9" width="4.5" height="4.5" rx="0.75" />
    <rect x="9" y="9" width="4.5" height="4.5" rx="0.75" />
  </svg>
);

export const LogOutIcon: React.FC<React.SVGProps<SVGSVGElement>> = ({ className, ...props }) => (
  <svg
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.7"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={cn('w-3.75 h-3.75 shrink-0', className)}
    {...props}
  >
    <path d="M6.25 13.25h-3a1 1 0 0 1-1-1v-8.5a1 1 0 0 1 1-1h3" />
    <path d="M10.5 11 13.75 8 10.5 5" />
    <path d="M13.5 8H6.5" />
  </svg>
);
