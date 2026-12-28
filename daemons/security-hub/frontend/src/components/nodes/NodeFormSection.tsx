import type React from 'react';
import type { TestFeedback } from '../../hooks/useNodeConnectionTest';
import { AlertTriangleIcon, Badge, Button, CheckIcon } from '../ui';

interface NodeFormSectionProps {
  name: string;
  url: string;
  token: string;
  saving: boolean;
  testing: boolean;
  testFeedback: TestFeedback | null;
  onNameChange: (value: string) => void;
  onUrlChange: (value: string) => void;
  onTokenChange: (value: string) => void;
  onSave: () => void;
  onTestConnection: () => void;
  onClose: () => void;
}

const INPUT_CLASS =
  'bg-slate-800 border border-slate-700 text-slate-50 px-3 py-2 rounded-md text-[13px] w-full focus:border-sky-400 focus:outline-none';

/**
 * Form section inside NodesModal for adding/updating a remote LAN agent and testing connectivity.
 */
export const NodeFormSection: React.FC<NodeFormSectionProps> = ({
  name,
  url,
  token,
  saving,
  testing,
  testFeedback,
  onNameChange,
  onUrlChange,
  onTokenChange,
  onSave,
  onTestConnection,
  onClose,
}) => {
  return (
    <div className="inset-panel">
      <div className="font-bold text-xs text-slate-400 uppercase">Add or edit node</div>
      <input
        id="inp-node-name"
        aria-label="Node name"
        className={INPUT_CLASS}
        placeholder="Node name"
        value={name}
        onChange={(e) => onNameChange(e.target.value)}
      />
      <input
        id="inp-node-url"
        aria-label="Agent URL"
        className={INPUT_CLASS}
        placeholder="Agent URL"
        value={url}
        onChange={(e) => onUrlChange(e.target.value)}
      />
      <input
        id="inp-node-token"
        aria-label="Agent token"
        className={INPUT_CLASS}
        type="password"
        placeholder="Agent token"
        value={token}
        onChange={(e) => onTokenChange(e.target.value)}
      />
      <div className="flex gap-2 mt-1">
        <Button variant="primary" disabled={saving} onClick={onSave}>
          {saving ? 'Saving...' : 'Save'}
        </Button>
        <Button
          id="btn-test-node"
          variant="secondary"
          disabled={testing}
          onClick={onTestConnection}
        >
          {testing ? 'Testing...' : 'Test connection'}
        </Button>
        <Button variant="ghost" onClick={onClose}>
          Close
        </Button>
      </div>

      {testFeedback && (
        <div id="test-node-result" className="mt-2">
          {testFeedback.kind === 'info' && (
            <Badge tone="warn" className="w-full justify-start px-3 py-2">
              {testFeedback.text}
            </Badge>
          )}
          {testFeedback.kind === 'ok' && (
            <Badge tone="ok" className="w-full justify-start px-3 py-2 gap-1.5">
              <CheckIcon />
              <span>
                {['Connected', testFeedback.latency, testFeedback.osVersion]
                  .filter(Boolean)
                  .join(' · ')}
              </span>
            </Badge>
          )}
          {testFeedback.kind === 'error' && (
            <Badge tone="crit" className="w-full justify-start px-3 py-2 gap-1.5">
              <AlertTriangleIcon />
              <span>{testFeedback.text}</span>
            </Badge>
          )}
        </div>
      )}
    </div>
  );
};
