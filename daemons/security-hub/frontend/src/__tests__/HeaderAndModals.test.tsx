import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { BrokenLinkageModal } from '../components/BrokenLinkageModal';
import { ConfirmModal } from '../components/ConfirmModal';
import { Header } from '../components/Header';
import { LoginView } from '../components/LoginView';
import { NodeBar } from '../components/NodeBar';
import { ALL_NODES_SCAN_VALUE, ScanNodeModal } from '../components/ScanNodeModal';
import { UpdateModal } from '../components/UpdateModal';
import type { NodeInfo, PendingUpdateRequest } from '../types';

const sampleNodes: NodeInfo[] = [
  { name: 'Axis', role: 'hub', status: 'approved', online: true },
  { name: 'Atlas', role: 'agent', status: 'approved', online: true, url: 'http://atlas.lan:10247' },
];

afterEach(() => {
  cleanup();
});

describe('Header & UserMenuDropdown', () => {
  it('hides action controls when unauthenticated', () => {
    render(
      <Header
        authenticated={false}
        username=""
        authMethod=""
        pendingNodesCount={2}
        isScanning={false}
        scanProgressText=""
        onOpenNodesModal={vi.fn()}
        onOpenScanNodeModal={vi.fn()}
        onRegisterPasskey={vi.fn()}
        onLogout={vi.fn()}
      />
    );

    expect(screen.getByText('Security Hub')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Scan$/i })).not.toBeInTheDocument();
  });

  it('renders concise pending banner, single Scan button, and user dropdown actions', async () => {
    const onOpenNodesModal = vi.fn();
    const onOpenScanNodeModal = vi.fn();
    const onRegisterPasskey = vi.fn();
    const onLogout = vi.fn();

    const { rerender } = render(
      <Header
        authenticated={true}
        username="jaewook"
        authMethod="passkey"
        pendingNodesCount={3}
        isScanning={false}
        scanProgressText=""
        onOpenNodesModal={onOpenNodesModal}
        onOpenScanNodeModal={onOpenScanNodeModal}
        onRegisterPasskey={onRegisterPasskey}
        onLogout={onLogout}
      />
    );

    const pendingBanner = screen.getByRole('button', { name: /3\s*pending/i });
    fireEvent.click(pendingBanner);
    expect(onOpenNodesModal).toHaveBeenCalledTimes(1);

    expect(screen.queryByRole('button', { name: /Task Logs/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Scan Single Node/i })).not.toBeInTheDocument();

    const scanButton = screen.getByRole('button', { name: /^Scan$/i });
    const scanIcon = scanButton.querySelector('svg');
    expect(scanIcon).toHaveAttribute('aria-hidden', 'true');
    expect(scanIcon).not.toHaveClass('motion-safe:animate-spin');
    fireEvent.click(scanButton);
    expect(onOpenScanNodeModal).toHaveBeenCalledTimes(1);

    // Open Headless UI user menu
    fireEvent.click(screen.getByRole('button', { name: /jaewook/i }));
    expect(await screen.findByText('jaewook (PASSKEY)')).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: /Dashboard/i })).toHaveAttribute(
      'href',
      'https://auth.jaewook.dev/if/user/#/library'
    );

    fireEvent.click(screen.getByRole('menuitem', { name: 'Register passkey' }));
    expect(onRegisterPasskey).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: /jaewook/i }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /Sign out/i }));
    expect(onLogout).toHaveBeenCalledTimes(1);

    // Verify active scan state disables scan button and shows progress pill
    rerender(
      <Header
        authenticated={true}
        username="jaewook"
        authMethod="passkey"
        pendingNodesCount={0}
        isScanning={true}
        scanProgressText="[Atlas] Scanning packages..."
        onOpenNodesModal={onOpenNodesModal}
        onOpenScanNodeModal={onOpenScanNodeModal}
        onRegisterPasskey={onRegisterPasskey}
        onLogout={onLogout}
      />
    );

    expect(screen.getByText('[Atlas] Scanning packages...')).toBeInTheDocument();
    const scanningButton = screen.getByRole('button', { name: /Scanning\.\.\./i });
    expect(scanningButton).toBeDisabled();
    expect(scanningButton.querySelector('svg')).toHaveClass('motion-safe:animate-spin');
  });
});

describe('NodeBar', () => {
  it('displays scanning badge on actively scanning node chips', () => {
    const onSelect = vi.fn();
    render(
      <NodeBar
        approvedNodes={sampleNodes}
        scanningNodes={['Atlas']}
        currentNodeFilter="all"
        onSelectNodeFilter={onSelect}
        onOpenNodesModal={vi.fn()}
      />
    );

    const atlasBtn = screen.getByRole('button', { name: /Atlas/i });
    expect(atlasBtn).toHaveClass('scanning');
    expect(atlasBtn).toHaveTextContent('Scanning');

    const axisBtn = screen.getByRole('button', { name: /Axis/i });
    expect(axisBtn).not.toHaveClass('scanning');

    fireEvent.click(atlasBtn);
    expect(onSelect).toHaveBeenCalledWith('Atlas');
  });

  it('marks All nodes pill as scanning when every approved node is scanning', () => {
    const onOpenNodes = vi.fn();
    render(
      <NodeBar
        approvedNodes={sampleNodes}
        scanningNodes={['Axis', 'Atlas']}
        currentNodeFilter="all"
        onSelectNodeFilter={vi.fn()}
        onOpenNodesModal={onOpenNodes}
      />
    );

    const allBtn = screen.getByRole('button', { name: /All nodes \(2\)/i });
    expect(allBtn).toHaveClass('scanning');
    expect(allBtn).toHaveTextContent('Scanning');

    fireEvent.click(screen.getByRole('button', { name: 'Manage nodes' }));
    expect(onOpenNodes).toHaveBeenCalledTimes(1);
  });
});

describe('ScanNodeModal', () => {
  it('defaults to All nodes when filter is all and triggers full scan with empty node string', async () => {
    const onStart = vi.fn();
    const onClose = vi.fn();
    render(
      <ScanNodeModal
        open={true}
        approvedNodes={sampleNodes}
        scanningNodes={[]}
        currentNodeFilter="all"
        isScanActive={false}
        onStartNodeScan={onStart}
        onClose={onClose}
      />
    );

    const allRadio = (await screen.findByDisplayValue(ALL_NODES_SCAN_VALUE)) as HTMLInputElement;
    expect(allRadio.checked).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: /Start scan/i }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onStart).toHaveBeenCalledWith('');
  });

  it('pre-selects current node filter and resets selection when closed', async () => {
    const onStart = vi.fn();
    const onClose = vi.fn();
    const { rerender } = render(
      <ScanNodeModal
        open={true}
        approvedNodes={sampleNodes}
        scanningNodes={[]}
        currentNodeFilter="Atlas"
        isScanActive={false}
        onStartNodeScan={onStart}
        onClose={onClose}
      />
    );

    const atlasRadio = (await screen.findByDisplayValue('Atlas')) as HTMLInputElement;
    expect(atlasRadio.checked).toBe(true);

    fireEvent.click(screen.getByDisplayValue('Axis'));
    expect((screen.getByDisplayValue('Axis') as HTMLInputElement).checked).toBe(true);

    rerender(
      <ScanNodeModal
        open={false}
        approvedNodes={sampleNodes}
        scanningNodes={[]}
        currentNodeFilter="Atlas"
        isScanActive={false}
        onStartNodeScan={onStart}
        onClose={onClose}
      />
    );
    rerender(
      <ScanNodeModal
        open={true}
        approvedNodes={sampleNodes}
        scanningNodes={[]}
        currentNodeFilter="Atlas"
        isScanActive={false}
        onStartNodeScan={onStart}
        onClose={onClose}
      />
    );

    const reopenedAtlasRadio = (await screen.findByDisplayValue('Atlas')) as HTMLInputElement;
    expect(reopenedAtlasRadio.checked).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: /Start scan/i }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onStart).toHaveBeenCalledWith('Atlas');
  });
});

describe('UpdateModal', () => {
  it('hides Docker rollback/backup options for non-Docker targets', () => {
    render(
      <UpdateModal
        request={{
          node: 'Atlas',
          target_type: 'apt',
          target_name: 'openssl',
          current_version: '3.0.13',
          target_version: '3.0.14',
          broken_linkage: false,
          stateful: false,
        }}
        onConfirm={vi.fn()}
        onClose={vi.fn()}
      />
    );

    expect(screen.getByText('Update openssl?')).toBeInTheDocument();
    expect(screen.queryByText(/Rollback snapshot included/i)).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Update' })).toBeInTheDocument();
  });

  it('configures stateful Docker backup and dead-man options without permanent rollback badge', async () => {
    const onConfirm = vi.fn();
    const dockerReq: PendingUpdateRequest = {
      node: 'Axis',
      target_type: 'docker',
      target_name: 'postgres',
      current_version: '16.2',
      target_version: '16.4',
      broken_linkage: false,
      stateful: true,
    };

    render(<UpdateModal request={dockerReq} onConfirm={onConfirm} onClose={vi.fn()} />);

    expect(await screen.findByText('Update postgres?')).toBeInTheDocument();
    expect(screen.getByText(/Rollback snapshot included/i)).toBeInTheDocument();
    expect(document.getElementById('modal-crit-badge')).toBeNull();

    const deadManChk = document.getElementById('chk-deadman') as HTMLInputElement;
    const backupChk = document.getElementById('chk-backup') as HTMLInputElement;
    expect(deadManChk.checked).toBe(true);
    expect(backupChk.checked).toBe(true);

    // Clicking the backup info help button must not toggle the backup checkbox
    fireEvent.click(screen.getByRole('button', { name: 'Volume backup details' }));
    expect(backupChk.checked).toBe(true);

    fireEvent.click(deadManChk);
    fireEvent.click(screen.getByRole('button', { name: 'Update' }));

    expect(onConfirm).toHaveBeenCalledWith(dockerReq, true, false);
  });
});

describe('ConfirmModal', () => {
  it('places Cancel before the confirm button and invokes callbacks cleanly', async () => {
    const onConfirm = vi.fn();
    const onCancel = vi.fn();
    render(
      <ConfirmModal
        state={{
          open: true,
          title: 'Remove Atlas?',
          description: 'Remove "Atlas" from registered nodes?',
          confirmLabel: 'Remove',
          danger: true,
        }}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />
    );

    const confirmBtn = await screen.findByRole('button', { name: 'Remove' });
    const cancelBtn = screen.getByRole('button', { name: 'Cancel' });
    expect(confirmBtn).toHaveClass('btn-danger');
    expect(
      Boolean(cancelBtn.compareDocumentPosition(confirmBtn) & Node.DOCUMENT_POSITION_FOLLOWING)
    ).toBe(true);

    fireEvent.click(confirmBtn);
    expect(onConfirm).toHaveBeenCalledTimes(1);

    fireEvent.click(cancelBtn);
    expect(onCancel).toHaveBeenCalledTimes(1);
  });
});

describe('BrokenLinkageModal', () => {
  it('renders concise broken linkage title and diagnostic output', async () => {
    const onClose = vi.fn();
    render(
      <BrokenLinkageModal
        open={true}
        pkgName="ffmpeg"
        details="Library not loaded: libdav1d.7.dylib"
        onClose={onClose}
      />
    );

    expect(await screen.findByText('Broken linkage')).toBeInTheDocument();
    expect(screen.getByText('ffmpeg')).toBeInTheDocument();
    expect(screen.getByText('Missing or incompatible shared libraries:')).toBeInTheDocument();
    expect(screen.getByText('Library not loaded: libdav1d.7.dylib')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe('LoginView', () => {
  it('renders concise SSO and passkey sign-in controls while preserving the emergency divider', () => {
    const onPasskeyLogin = vi.fn();
    render(<LoginView onPasskeyLogin={onPasskeyLogin} />);

    expect(screen.getByText('Administrators only')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Sign in with NAL' })).toHaveAttribute(
      'href',
      '/api/auth/oidc/login'
    );
    expect(screen.getByText('— OR EMERGENCY / OFFLINE ACCESS —')).toBeInTheDocument();
    expect(screen.getByText('Passkeys work even when SSO is unavailable.')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Sign in with passkey' }));
    expect(onPasskeyLogin).toHaveBeenCalledTimes(1);
  });
});
