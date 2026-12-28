import type React from 'react';
import { useEffect, useState } from 'react';
import type { PendingUpdateRequest } from '../types';
import { Modal } from './Modal';
import { Button, CheckIcon, HelpTooltip } from './ui';

interface UpdateModalProps {
  request: PendingUpdateRequest | null;
  onConfirm: (req: PendingUpdateRequest, runBackup: boolean, enableDeadMan: boolean) => void;
  onClose: () => void;
}

/**
 * Confirmation dialog for applying Docker container or host package updates.
 */
export const UpdateModal: React.FC<UpdateModalProps> = ({ request, onConfirm, onClose }) => {
  const [runBackup, setRunBackup] = useState(false);
  const [enableDeadMan, setEnableDeadMan] = useState(true);

  useEffect(() => {
    if (request) {
      setRunBackup(Boolean(request.stateful));
      setEnableDeadMan(true);
    }
  }, [request]);

  const isDocker = request?.target_type === 'docker';

  return (
    <Modal
      id="modal-update"
      open={Boolean(request)}
      onClose={onClose}
      title={request ? <span id="modal-title">Update {request.target_name}?</span> : null}
    >
      {request && (
        <>
          <p id="modal-desc" className="text-slate-400 text-[13px] mt-2 mb-4">
            <span>{request.node} · </span>
            <code className="font-mono text-slate-200">{request.current_version}</code>
            <span> → </span>
            <code className="font-mono text-slate-200">{request.target_version}</code>
          </p>

          {isDocker && (
            <div className="inset-panel">
              <div id="lbl-snapshot" className="flex items-center gap-2 text-emerald-300">
                <CheckIcon />
                <span className="text-slate-200">Rollback snapshot included</span>
                <HelpTooltip
                  label="Rollback snapshot details"
                  content="Records current image digest and compose/env files before updating."
                />
              </div>

              <label id="lbl-deadman" className="flex gap-2 items-center cursor-pointer">
                <input
                  type="checkbox"
                  id="chk-deadman"
                  className="accent-sky-400 cursor-pointer"
                  checked={enableDeadMan}
                  onChange={(e) => setEnableDeadMan(e.target.checked)}
                />
                <span>Automatically roll back if unhealthy after 60s</span>
              </label>

              <div className="flex items-center gap-1.5">
                <label id="lbl-backup" className="flex gap-2 items-center cursor-pointer">
                  <input
                    type="checkbox"
                    id="chk-backup"
                    className="accent-sky-400 cursor-pointer"
                    checked={runBackup}
                    onChange={(e) => setRunBackup(e.target.checked)}
                  />
                  <span>Back up volumes before updating</span>
                </label>
                <HelpTooltip
                  label="Volume backup details"
                  content="Runs ./batch/backup-volumes.sh when configured, or creates a verified local archive."
                />
              </div>
            </div>
          )}

          <div className="flex gap-2.5 justify-end mt-4">
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button
              id="btn-confirm-update"
              variant="primary"
              onClick={() => onConfirm(request, runBackup, enableDeadMan)}
            >
              Update
            </Button>
          </div>
        </>
      )}
    </Modal>
  );
};
