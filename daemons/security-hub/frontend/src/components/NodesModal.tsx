import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';
import { useNodeConnectionTest } from '../hooks/useNodeConnectionTest';
import type { NodeInfo } from '../types';
import { Modal } from './Modal';
import { NodeFormSection, PendingNodesSection, RegisteredNodesList } from './nodes';
import { HelpTooltip } from './ui';

interface NodesModalProps {
  open: boolean;
  nodes: NodeInfo[];
  onApproveNode: (name: string) => void;
  onRejectNode: (name: string) => void;
  onDeleteNode: (name: string) => void;
  onSaveNode: (name: string, url: string, token: string) => Promise<boolean>;
  onUnauthorized?: () => void;
  onClose: () => void;
}

/**
 * Modal coordinating pending agent approvals, registered node management, and connection testing.
 */
export const NodesModal: React.FC<NodesModalProps> = ({
  open,
  nodes,
  onApproveNode,
  onRejectNode,
  onDeleteNode,
  onSaveNode,
  onUnauthorized,
  onClose,
}) => {
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [token, setToken] = useState('');
  const [saving, setSaving] = useState(false);
  const openEpochRef = useRef(0);

  const handleAutoFillName = useCallback((discoveredName: string) => {
    setName((prev) => (prev.trim() ? prev : discoveredName));
  }, []);

  const connectionTest = useNodeConnectionTest({
    open,
    onAutoFillName: handleAutoFillName,
    onUnauthorized,
  });

  useEffect(() => {
    if (!open) {
      openEpochRef.current += 1;
      setSaving(false);
    }
  }, [open]);

  useEffect(() => {
    return () => {
      openEpochRef.current += 1;
    };
  }, []);

  const handleSave = async () => {
    if (saving) return;
    const trimmedName = name.trim();
    const trimmedUrl = url.trim();
    const trimmedToken = token.trim();
    if (!trimmedName || !trimmedUrl) {
      toast.error('Enter both node name and agent URL.');
      return;
    }
    const epoch = openEpochRef.current;
    setSaving(true);
    try {
      const ok = await onSaveNode(trimmedName, trimmedUrl, trimmedToken);
      if (epoch !== openEpochRef.current) return;
      if (ok) {
        connectionTest.resetTest();
        setName('');
        setUrl('');
        setToken('');
      }
    } finally {
      if (epoch === openEpochRef.current) {
        setSaving(false);
      }
    }
  };

  const pendingNodes = nodes.filter((n) => n.status === 'pending');
  const activeNodes = nodes.filter((n) => !n.status || n.status === 'approved');
  const rejectedNodes = nodes.filter((n) => n.status === 'rejected');

  return (
    <Modal
      id="modal-nodes"
      open={open}
      onClose={onClose}
      titleId="modal-nodes-title"
      title="Manage nodes"
      panelClassName="max-h-[90vh] overflow-y-auto"
    >
      <div className="flex items-center gap-1.5 text-slate-400 text-[13px] mt-2 mb-3.5">
        <span>Approve discovered agents or add a node manually.</span>
        <HelpTooltip
          label="Agent setup instructions"
          content="Run ./security-hub agent run on remote LAN hosts. Uninstalled components (such as Docker) are skipped automatically."
        />
      </div>

      <PendingNodesSection
        pendingNodes={pendingNodes}
        onApproveNode={onApproveNode}
        onRejectNode={onRejectNode}
      />

      <RegisteredNodesList
        activeNodes={activeNodes}
        rejectedNodes={rejectedNodes}
        onApproveNode={onApproveNode}
        onDeleteNode={onDeleteNode}
      />

      <NodeFormSection
        name={name}
        url={url}
        token={token}
        saving={saving}
        testing={connectionTest.testing}
        testFeedback={connectionTest.testFeedback}
        onNameChange={setName}
        onUrlChange={setUrl}
        onTokenChange={setToken}
        onSave={() => void handleSave()}
        onTestConnection={() => void connectionTest.runTest(url, token)}
        onClose={onClose}
      />
    </Modal>
  );
};
