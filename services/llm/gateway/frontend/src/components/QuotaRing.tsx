export function toQuotaPercent(remaining: number, limit: number): number {
  if (limit <= 0) {
    return 0;
  }
  return Math.max(0, Math.min(100, Math.round((remaining / limit) * 100)));
}

export interface QuotaRingProps {
  percent: number;
  size?: number;
  strokeWidth?: number;
  tone?: 'primary' | 'fallback' | 'exhausted';
  className?: string;
}

export function QuotaRing({
  percent,
  size = 18,
  strokeWidth = 2.5,
  tone = 'primary',
  className = '',
}: QuotaRingProps) {
  const clamped = Math.max(0, Math.min(100, Math.round(percent)));
  const center = size / 2;
  const radius = (size - strokeWidth) / 2;
  const circumference = 2 * Math.PI * radius;
  const dashOffset = circumference * (1 - clamped / 100);

  let strokeClass: string;
  if (tone === 'exhausted' || clamped === 0) {
    strokeClass = 'stroke-rose-500 dark:stroke-rose-400';
  } else if (tone === 'fallback' || clamped <= 25) {
    strokeClass = 'stroke-amber-500 dark:stroke-amber-400';
  } else {
    strokeClass = 'stroke-violet-600 dark:stroke-violet-400';
  }

  return (
    <svg
      width={size}
      height={size}
      viewBox={`0 0 ${size} ${size}`}
      aria-hidden="true"
      data-testid="quota-ring"
      data-percent={clamped}
      className={`-rotate-90 shrink-0 ${className}`}
    >
      <circle
        cx={center}
        cy={center}
        r={radius}
        fill="none"
        strokeWidth={strokeWidth}
        className="stroke-zinc-200 dark:stroke-zinc-700"
      />
      <circle
        cx={center}
        cy={center}
        r={radius}
        fill="none"
        strokeWidth={strokeWidth}
        strokeDasharray={circumference}
        strokeDashoffset={dashOffset}
        strokeLinecap="round"
        strokeOpacity={clamped === 0 ? 0 : 1}
        className={`${strokeClass} transition-[stroke-dashoffset] duration-300 ease-out`}
      />
    </svg>
  );
}
