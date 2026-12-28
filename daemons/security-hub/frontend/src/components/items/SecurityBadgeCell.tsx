import type React from 'react';
import { useState } from 'react';
import { cn } from '../../lib/cn';
import { isSafeHttpUrl } from '../../lib/domain';
import type { ManagedItem } from '../../types';
import { AlertTriangleIcon, Badge, CheckIcon, ChevronRightIcon, ExternalLinkIcon } from '../ui';

interface SecurityBadgeCellProps {
  item: ManagedItem;
  onOpenBrokenLinkage: (pkgName: string, details: string) => void;
}

const LINKAGE_BTN_CLASS =
  'badge crit cursor-pointer border-red-500/45 hover:bg-red-500/28 hover:border-red-500 hover:text-white hover:-translate-y-px transition-all';

/**
 * Renders CVE severity counts, on-demand CVE identifiers, and broken linkage triggers.
 */
export const SecurityBadgeCell: React.FC<SecurityBadgeCellProps> = ({
  item,
  onOpenBrokenLinkage,
}) => {
  const [cvesOpen, setCvesOpen] = useState(false);
  const detailsText = item.linkage_details || 'Missing shared library dependency';
  const hasHighOrCrit = item.crit_count > 0 || item.high_count > 0;
  const vulns = item.vulnerabilities ?? [];

  if (!item.broken_linkage && !hasHighOrCrit) {
    return (
      <Badge tone="ok">
        <CheckIcon />
        <span>0 CVEs</span>
      </Badge>
    );
  }

  return (
    <div className="flex flex-col gap-1 items-start">
      {item.broken_linkage && (
        <button
          type="button"
          className={LINKAGE_BTN_CLASS}
          title="View broken linkage details"
          onClick={() => onOpenBrokenLinkage(item.name, detailsText)}
        >
          <AlertTriangleIcon />
          <span>Broken linkage</span>
        </button>
      )}

      {hasHighOrCrit && (
        <div className="flex flex-col gap-1 items-start">
          <div className="flex items-center gap-1.5 flex-wrap">
            <Badge tone="crit">
              {item.crit_count} critical · {item.high_count} high
            </Badge>
            {vulns.length > 0 && (
              <button
                type="button"
                aria-expanded={cvesOpen}
                onClick={() => setCvesOpen((prev) => !prev)}
                className="inline-flex items-center gap-1 text-xs text-slate-400 hover:text-slate-200 cursor-pointer bg-transparent border-0 p-0"
              >
                <ChevronRightIcon
                  size={12}
                  className={cn('motion-safe:transition-transform', cvesOpen && 'rotate-90')}
                />
                <span>CVEs ({vulns.length})</span>
              </button>
            )}
          </div>

          {cvesOpen && vulns.length > 0 && (
            <ul className="m-0 pl-0 list-none flex flex-wrap gap-1.5 pt-0.5">
              {vulns.map((vuln) => (
                <li key={vuln.id}>
                  {vuln.url && isSafeHttpUrl(vuln.url) ? (
                    <a
                      href={vuln.url}
                      target="_blank"
                      rel="noopener noreferrer"
                      title={vuln.summary || vuln.id}
                      className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-900 px-1.75 py-0.5 font-mono text-[11px] text-sky-300 hover:border-sky-400 no-underline"
                    >
                      <span>{vuln.id}</span>
                      <ExternalLinkIcon size={11} />
                    </a>
                  ) : (
                    <span
                      title={vuln.summary || undefined}
                      className="inline-flex items-center rounded border border-slate-700 bg-slate-900 px-1.75 py-0.5 font-mono text-[11px] text-slate-300"
                    >
                      {vuln.id}
                    </span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
};
