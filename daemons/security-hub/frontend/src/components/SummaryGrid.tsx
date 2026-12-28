import type React from 'react';
import { useMemo } from 'react';
import { cn } from '../lib/cn';
import type { ManagedItem } from '../types';
import { HelpTooltip } from './ui';

interface SummaryGridProps {
  items: ManagedItem[];
  scannedAt?: string;
}

interface StatCardProps {
  accentBorderClass: string;
  label: string;
  helpLabel?: string;
  helpContent?: React.ReactNode;
  value: string;
  valueClass: string;
  valueId: string;
  valueTitle?: string;
  subtitle: string;
  subtitleId?: string;
}

const StatCard: React.FC<StatCardProps> = ({
  accentBorderClass,
  label,
  helpLabel,
  helpContent,
  value,
  valueClass,
  valueId,
  valueTitle,
  subtitle,
  subtitleId,
}) => (
  <div
    className={cn(
      'bg-slate-800 border border-slate-700 border-l-4 rounded-xl px-5 py-4.5',
      accentBorderClass
    )}
  >
    <div className="flex items-center gap-1.5 text-xs uppercase tracking-wider text-slate-400">
      <span>{label}</span>
      {helpLabel && helpContent && <HelpTooltip label={helpLabel} content={helpContent} />}
    </div>
    <div
      className={cn('text-[26px] leading-tight font-extrabold my-1.5', valueClass)}
      id={valueId}
      title={valueTitle}
    >
      {value}
    </div>
    <div className="text-xs text-slate-400" id={subtitleId}>
      {subtitle}
    </div>
  </div>
);

function formatLastScanDisplay(scannedAt?: string): {
  primary: string;
  secondary: string;
  isoTitle?: string;
} {
  if (!scannedAt || String(scannedAt).startsWith('0001-')) {
    return { primary: 'Not yet run', secondary: 'Run a scan to check nodes' };
  }
  const date = new Date(scannedAt);
  if (Number.isNaN(date.getTime())) {
    return { primary: 'Not yet run', secondary: 'Run a scan to check nodes' };
  }
  try {
    return {
      primary: date.toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
      }),
      secondary: date.toLocaleDateString(undefined, {
        year: 'numeric',
        month: 'short',
        day: 'numeric',
      }),
      isoTitle: date.toLocaleString(),
    };
  } catch {
    return {
      primary: date.toLocaleString(),
      secondary: date.toISOString().slice(0, 10),
      isoTitle: date.toISOString(),
    };
  }
}

/**
 * Displays aggregate vulnerabilities, LTS / EoL, updates, and prominent last scan timestamp.
 */
export const SummaryGrid: React.FC<SummaryGridProps> = ({ items, scannedAt }) => {
  const stats = useMemo(() => {
    let crit = 0;
    let high = 0;
    let eol = 0;
    let outdated = 0;
    let skipped = 0;
    let broken = 0;
    for (const item of items) {
      crit += item.crit_count || 0;
      high += item.high_count || 0;
      if (item.eol && (item.eol.status === 'expired' || item.eol.status === 'expiring_soon')) {
        eol++;
      }
      if (item.outdated) outdated++;
      if (item.skipped) skipped++;
      if (item.broken_linkage) broken++;
    }
    return { crit, high, eol, outdated, skipped, broken };
  }, [items]);

  const lastScan = formatLastScanDisplay(scannedAt);

  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4 mb-6">
      <StatCard
        accentBorderClass="border-l-red-500"
        label="Vulnerabilities"
        helpLabel="Vulnerability scanner details"
        helpContent="Scanned with OSV.dev and Trivy"
        value={`${stats.crit} critical · ${stats.high} high`}
        valueClass="text-red-300"
        valueId="stat-cves"
        subtitle={
          stats.crit + stats.high === 0
            ? 'No high or critical findings'
            : 'Critical and high severity'
        }
        subtitleId="stat-cves-sub"
      />
      <StatCard
        accentBorderClass="border-l-amber-500"
        label="LTS / EoL Window"
        helpLabel="LTS and EoL tracking details"
        helpContent="Tracked via endoflife.date and vendor support windows"
        value={String(stats.eol)}
        valueClass="text-amber-300"
        valueId="stat-eol"
        subtitle="Expired or expiring"
      />
      <StatCard
        accentBorderClass="border-l-amber-500"
        label="Updates"
        value={String(stats.outdated)}
        valueClass="text-slate-50"
        valueId="stat-outdated"
        subtitle={`${stats.skipped} skipped · ${stats.broken} broken`}
        subtitleId="stat-outdated-sub"
      />
      <StatCard
        accentBorderClass="border-l-emerald-500"
        label="Last scan"
        value={lastScan.primary}
        valueClass="text-emerald-300 text-[22px]"
        valueId="stat-last-scan"
        valueTitle={lastScan.isoTitle}
        subtitle={lastScan.secondary}
        subtitleId="stat-last-scan-date"
      />
    </div>
  );
};
