import type React from 'react';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';
import { isNodeScanningName } from '../lib/domain';
import type { NodeInfo } from '../types';
import { Modal } from './Modal';
import { Badge, Button, type DotStatus, RefreshIcon, StatusDot } from './ui';

export const ALL_NODES_SCAN_VALUE = '__all__';

interface ScanNodeModalProps {
  open: boolean;
  approvedNodes: NodeInfo[];
  scanningNodes: string[];
  currentNodeFilter: string;
  isScanActive: boolean;
  onStartNodeScan: (targetNode: string) => void;
  onClose: () => void;
}

/**
 * Modal dialog allowing selection of scan scope (all approved nodes or a single node).
 */
export const ScanNodeModal: React.FC<ScanNodeModalProps> = ({
  open,
  approvedNodes,
  scanningNodes,
  currentNodeFilter,
  isScanActive,
  onStartNodeScan,
  onClose,
}) => {
  const [selectedScope, setSelectedScope] = useState('');

  useEffect(() => {
    if (!open || approvedNodes.length === 0) {
      setSelectedScope('');
      return;
    }

    setSelectedScope((prev) => {
      if (prev === ALL_NODES_SCAN_VALUE) return ALL_NODES_SCAN_VALUE;
      if (prev) {
        const prevMatch = approvedNodes.find((n) => n.name.toLowerCase() === prev.toLowerCase());
        if (prevMatch) return prevMatch.name;
      }
      if (currentNodeFilter && currentNodeFilter !== 'all') {
        const filterMatch = approvedNodes.find(
          (n) => n.name.toLowerCase() === currentNodeFilter.toLowerCase()
        );
        if (filterMatch) return filterMatch.name;
      }
      return ALL_NODES_SCAN_VALUE;
    });
  }, [open, approvedNodes, currentNodeFilter]);

  const confirmDisabled = isScanActive || approvedNodes.length === 0 || !selectedScope;
  const isAllScanning =
    approvedNodes.length > 0 &&
    approvedNodes.every((node) => isNodeScanningName(scanningNodes, node.name));

  const handleConfirm = () => {
    if (!selectedScope) {
      toast.error('Select a scan target.');
      return;
    }
    const target = selectedScope === ALL_NODES_SCAN_VALUE ? '' : selectedScope;
    onClose();
    onStartNodeScan(target);
  };

  return (
    <Modal
      id="modal-scan-node"
      open={open}
      onClose={onClose}
      titleId="modal-scan-node-title"
      title="Scan"
    >
      <p className="text-slate-400 text-[13px] mt-2 mb-3.5">Choose what to scan.</p>

      <div id="scan-node-modal-list" className="inset-panel max-h-[340px] overflow-y-auto mb-4">
        {approvedNodes.length === 0 ? (
          <div className="text-slate-400 text-[13px] p-3 text-center">
            No approved nodes available.
          </div>
        ) : (
          <>
            <label className="scan-node-option" htmlFor="scan-node-radio-all">
              <input
                type="radio"
                id="scan-node-radio-all"
                name="scan-target-node"
                value={ALL_NODES_SCAN_VALUE}
                className="shrink-0"
                checked={selectedScope === ALL_NODES_SCAN_VALUE}
                onChange={() => setSelectedScope(ALL_NODES_SCAN_VALUE)}
              />
              <div className="min-w-0 flex-1">
                <span className="inline-flex items-center flex-wrap gap-1.5">
                  <strong>All nodes ({approvedNodes.length})</strong>
                  {isAllScanning && (
                    <span className="node-scan-status">
                      <RefreshIcon size={10} className="motion-safe:animate-spin" />
                      <span>Scanning</span>
                    </span>
                  )}
                </span>
                <div className="text-xs text-slate-400 mt-1">
                  Inventory, vulnerabilities, and support across all nodes
                </div>
              </div>
            </label>

            <div id="btn-scan-node" className="flex flex-col gap-2.5">
              {approvedNodes.map((node, idx) => {
                const dot: DotStatus = node.online ? 'green' : 'amber';
                const scanning = isNodeScanningName(scanningNodes, node.name);
                const inputId = `scan-node-radio-${idx}`;

                return (
                  <label key={node.name} className="scan-node-option" htmlFor={inputId}>
                    <input
                      type="radio"
                      id={inputId}
                      name="scan-target-node"
                      value={node.name}
                      className="shrink-0"
                      checked={selectedScope === node.name}
                      onChange={() => setSelectedScope(node.name)}
                    />
                    <div className="min-w-0 flex-1">
                      <span className="inline-flex items-center flex-wrap gap-1.5">
                        <StatusDot status={scanning ? 'scanning' : dot} />
                        <strong>{node.name}</strong>
                        <Badge tone="skip" className="text-[11px] px-1.5 py-0.5 leading-none">
                          {node.role}
                        </Badge>
                        {node.os_version && (
                          <Badge tone="skip" className="text-[11px] px-1.5 py-0.5 leading-none">
                            {node.os_version}
                          </Badge>
                        )}
                        {scanning && (
                          <span className="node-scan-status">
                            <RefreshIcon size={10} className="motion-safe:animate-spin" />
                            <span>Scanning</span>
                          </span>
                        )}
                      </span>
                      <div className="text-xs text-slate-400 font-mono break-all mt-1.5">
                        {node.url || 'Local hub'}
                      </div>
                    </div>
                  </label>
                );
              })}
            </div>
          </>
        )}
      </div>

      <div className="flex gap-2.5 justify-end">
        <Button variant="ghost" onClick={onClose}>
          Cancel
        </Button>
        <Button
          id="btn-confirm-scan-node"
          variant="primary"
          disabled={confirmDisabled}
          onClick={handleConfirm}
          className="inline-flex items-center gap-1.5"
        >
          <RefreshIcon />
          <span>Start scan</span>
        </Button>
      </div>
    </Modal>
  );
};
