import type React from 'react';
import { UserMenuDropdown } from './UserMenuDropdown';
import { AlertTriangleIcon, Badge, Button, RefreshIcon } from './ui';

interface HeaderProps {
  authenticated: boolean;
  username: string;
  authMethod: string;
  pendingNodesCount: number;
  isScanning: boolean;
  scanProgressText: string;
  onOpenNodesModal: () => void;
  onOpenScanNodeModal: () => void;
  onRegisterPasskey: () => void;
  onLogout: () => void;
}

/**
 * Top sticky navigation bar housing scan controls, pending node alert, and user account menu.
 */
export const Header: React.FC<HeaderProps> = ({
  authenticated,
  username,
  authMethod,
  pendingNodesCount,
  isScanning,
  scanProgressText,
  onOpenNodesModal,
  onOpenScanNodeModal,
  onRegisterPasskey,
  onLogout,
}) => {
  return (
    <header className="bg-surface-header border-b border-slate-700 px-8 py-4 flex flex-wrap justify-between items-center gap-3 sticky top-0 z-20">
      <div className="flex items-center gap-3 font-bold text-lg">
        <span className="bg-gradient-to-br from-sky-400 to-indigo-400 text-surface-header px-2 py-1 rounded-md text-xs font-extrabold">
          NAL
        </span>
        <span>Security Hub</span>
      </div>

      {authenticated && (
        <div className="flex flex-wrap items-center gap-2.5 text-[13px]" id="header-actions">
          {pendingNodesCount > 0 && (
            <div id="pending-nodes-container" className="inline-flex">
              <button
                type="button"
                id="pending-nodes-banner"
                className="btn badge warn cursor-pointer inline-flex items-center gap-1.5"
                onClick={onOpenNodesModal}
              >
                <AlertTriangleIcon />
                <span id="pending-nodes-count">{pendingNodesCount}</span>
                <span>pending</span>
              </button>
            </div>
          )}

          {isScanning && (
            <div id="scan-progress-box" className="inline-flex items-center">
              <Badge
                id="scan-progress-pill"
                tone="warn"
                className="font-mono max-w-[280px] overflow-hidden text-ellipsis whitespace-nowrap"
              >
                <RefreshIcon className="motion-safe:animate-spin" />
                <span id="scan-progress-text" className="truncate">
                  {scanProgressText || 'Scanning...'}
                </span>
              </Badge>
            </div>
          )}

          <Button
            variant="primary"
            id="btn-scan-now"
            disabled={isScanning}
            onClick={onOpenScanNodeModal}
            className="inline-flex items-center gap-1.5"
          >
            <RefreshIcon className={isScanning ? 'motion-safe:animate-spin' : undefined} />
            <span>{isScanning ? 'Scanning...' : 'Scan'}</span>
          </Button>

          <UserMenuDropdown
            username={username}
            authMethod={authMethod}
            onRegisterPasskey={onRegisterPasskey}
            onLogout={onLogout}
          />
        </div>
      )}
    </header>
  );
};
