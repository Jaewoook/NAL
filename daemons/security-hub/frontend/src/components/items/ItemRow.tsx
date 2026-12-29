import type React from 'react';
import { useState } from 'react';
import { cn } from '../../lib/cn';
import {
  formatTargetVersionOptionLabel,
  getDisplayResolvedVersion,
  getItemKey,
  getVersionReleaseUrl,
  resolveTargetVersion,
} from '../../lib/domain';
import type { ManagedItem, ServiceStatus } from '../../types';
import { Badge, ChevronRightIcon, type DotStatus, ExternalLinkIcon, StatusDot } from '../ui';
import { EolStatusCell } from './EolStatusCell';
import { ItemActionsCell } from './ItemActionsCell';
import { SecurityBadgeCell } from './SecurityBadgeCell';

interface ItemRowProps {
  item: ManagedItem;
  hubNode: string;
  showNodeBadge?: boolean;
  chosenVersion?: string;
  onSelectVersion: (itemKey: string, version: string) => void;
  onOpenBrokenLinkage: (pkgName: string, details: string) => void;
  onOpenUpdateModal: (item: ManagedItem, targetVersion: string) => void;
  onSkipItem: (item: ManagedItem, targetVersion: string) => void;
  onUnskipItem: (item: ManagedItem) => void;
  onRollbackService: (nodeName: string, serviceName: string) => void;
}

const serviceStatusBadges = new Map<
  ServiceStatus,
  { label: string; color: string; attention: boolean }
>([
  [
    'running',
    {
      label: 'Running',
      color: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/35',
      attention: false,
    },
  ],
  [
    'stopped',
    {
      label: 'Stopped',
      color: 'bg-amber-500/15 text-amber-300 border-amber-500/35',
      attention: true,
    },
  ],
  [
    'unknown',
    {
      label: 'Unknown',
      color: 'bg-slate-400/15 text-slate-300 border-slate-500/35',
      attention: true,
    },
  ],
]);

function getItemStatusDot(item: ManagedItem, serviceNeedsAttention: boolean): DotStatus {
  if (item.crit_count > 0 || item.broken_linkage || item.eol?.status === 'expired') {
    return 'red';
  }
  if (
    item.high_count > 0 ||
    item.eol?.status === 'expiring_soon' ||
    item.outdated ||
    serviceNeedsAttention
  ) {
    return 'amber';
  }
  return 'green';
}

function normalizeComparableUrl(raw?: string | null): string {
  return String(raw || '')
    .trim()
    .replace(/\/+$/, '');
}

/**
 * Renders a single managed component row with version selector and remediation actions.
 */
export const ItemRow: React.FC<ItemRowProps> = ({
  item,
  hubNode,
  showNodeBadge = true,
  chosenVersion,
  onSelectVersion,
  onOpenBrokenLinkage,
  onOpenUpdateModal,
  onSkipItem,
  onUnskipItem,
  onRollbackService,
}) => {
  const [digestOpen, setDigestOpen] = useState(false);
  const nodeName = item.node || hubNode || 'local';
  const itemKey = getItemKey(item, hubNode);
  const [showOlder, setShowOlder] = useState(false);
  const { tags, selectedVer, hasOlder } = resolveTargetVersion(item, chosenVersion, showOlder);
  const resolvedVersion = getDisplayResolvedVersion(item);
  const versionReleaseUrl = getVersionReleaseUrl(item, selectedVer);
  const serviceStatus = item.service_status && serviceStatusBadges.get(item.service_status);
  const dotStatus = getItemStatusDot(item, serviceStatus?.attention ?? false);
  const daemonUpdateAvailable =
    item.target_type === 'daemon' &&
    item.latest_version &&
    item.latest_version !== item.current_version;

  const subType =
    item.target_type === 'brew' || item.target_type === 'apt'
      ? item.target_type
      : item.image_ref || item.target_type;

  const normalizedReleaseUrl = normalizeComparableUrl(versionReleaseUrl);
  const normalizedNotesUrl = normalizeComparableUrl(item.release_notes_url);
  const hideNotesLink = Boolean(
    normalizedReleaseUrl && normalizedReleaseUrl === normalizedNotesUrl
  );

  return (
    <tr className="border-b border-slate-700 last:border-b-0 hover:bg-surface-hover transition-colors">
      <td className="px-4 py-3.5 align-middle">
        <div className="flex flex-col gap-0.75">
          {(showNodeBadge || item.critical_path) && (
            <div className="flex items-center gap-1.5 flex-wrap">
              {showNodeBadge && (
                <span className="bg-slate-400/15 text-slate-300 border border-slate-600 text-[11px] px-1.75 py-0.25 rounded font-semibold inline-flex items-center">
                  {nodeName}
                </span>
              )}
              {item.critical_path && (
                <Badge tone="warn" className="text-[10px] px-1.5 py-0.25">
                  Critical path
                </Badge>
              )}
            </div>
          )}
          <div className="flex items-center gap-1.75 flex-wrap font-bold text-[14.5px] text-slate-50 my-0.25">
            <StatusDot
              status={dotStatus}
              title={
                item.target_type === 'macos' && item.outdated && dotStatus === 'amber'
                  ? 'macOS update available'
                  : undefined
              }
            />
            <span>{item.name}</span>
            {serviceStatus && (
              <span
                className={cn(
                  'inline-flex items-center rounded-full px-2 py-0.5 text-[10.5px] font-semibold leading-none border',
                  serviceStatus.color
                )}
              >
                {serviceStatus.label}
              </span>
            )}
          </div>
          <div className="text-xs text-slate-400 font-mono break-all">{subType}</div>
        </div>
      </td>

      <td className="px-4 py-3.5 align-middle">
        <div className="flex items-center gap-1.5 flex-wrap">
          <span>{item.current_version}</span>
          {resolvedVersion && (
            <span
              className="text-xs font-mono text-sky-300 bg-sky-500/10 border border-sky-500/30 rounded px-1.5 py-0.5"
              title={`Resolved image version: ${resolvedVersion}`}
            >
              {resolvedVersion}
            </span>
          )}
        </div>
        {item.current_digest && (
          <div className="mt-0.5">
            <button
              type="button"
              aria-expanded={digestOpen}
              onClick={() => setDigestOpen((prev) => !prev)}
              className="inline-flex items-center gap-1 text-xs text-slate-400 hover:text-slate-200 cursor-pointer bg-transparent border-0 p-0"
            >
              <ChevronRightIcon
                size={12}
                className={cn('motion-safe:transition-transform', digestOpen && 'rotate-90')}
              />
              <span>Digest</span>
            </button>
            {digestOpen && (
              <div className="mt-1 text-xs text-slate-400 font-mono break-all">
                {item.current_digest}
              </div>
            )}
          </div>
        )}
      </td>

      <td className="px-4 py-3.5 align-middle">
        <SecurityBadgeCell item={item} onOpenBrokenLinkage={onOpenBrokenLinkage} />
      </td>

      <td className="px-4 py-3.5 align-middle">
        <EolStatusCell item={item} />
      </td>

      <td className="px-4 py-3.5 align-middle">
        <div className="flex items-center gap-1.5">
          {daemonUpdateAvailable ? (
            <Badge tone="warn">{item.latest_version} available</Badge>
          ) : (
            <div className="flex flex-col items-start gap-1">
              <select
                className="ver-select"
                aria-label={`Target version for ${item.name}`}
                title={selectedVer}
                value={selectedVer}
                onChange={(e) => onSelectVersion(itemKey, e.target.value)}
              >
                {tags.map((tag) => (
                  <option key={tag} value={tag}>
                    {formatTargetVersionOptionLabel(tag, item)}
                  </option>
                ))}
              </select>
              {hasOlder && (
                <button
                  type="button"
                  className="text-xs text-sky-400 hover:underline"
                  aria-expanded={showOlder}
                  aria-label={`${showOlder ? 'Hide' : 'Show'} older versions for ${item.name}`}
                  onClick={() => setShowOlder((expanded) => !expanded)}
                >
                  {showOlder ? 'Hide older versions' : 'Show older versions'}
                </button>
              )}
            </div>
          )}
          {versionReleaseUrl && (
            <a
              className="btn btn-ghost no-underline px-2 py-1 text-xs shrink-0 inline-flex items-center gap-1"
              href={versionReleaseUrl}
              target="_blank"
              rel="noopener noreferrer"
              title={`Open release page for ${selectedVer}`}
              aria-label={`Open release page for ${item.name} ${selectedVer}`}
            >
              <span>Release</span>
              <ExternalLinkIcon size={13} />
            </a>
          )}
        </div>
      </td>

      <td className="px-4 py-3.5 align-middle">
        <ItemActionsCell
          item={item}
          nodeName={nodeName}
          selectedVer={selectedVer}
          hideNotesLink={hideNotesLink}
          onOpenUpdateModal={onOpenUpdateModal}
          onSkipItem={onSkipItem}
          onUnskipItem={onUnskipItem}
          onRollbackService={onRollbackService}
        />
      </td>
    </tr>
  );
};
