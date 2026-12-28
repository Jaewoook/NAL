import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import App from '../App';
import type { DashboardResponse, SessionResponse } from '../types';

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
});

function renderDashboard(overrides?: Partial<DashboardResponse>) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData<SessionResponse>(['session'], { authenticated: true });
  client.setQueryData<DashboardResponse>(['dashboard'], {
    hub_node: 'Axis',
    nodes: [
      { name: 'Axis', role: 'hub', status: 'approved', online: true },
      { name: 'Atlas', role: 'agent', status: 'approved', online: true },
    ],
    scan: {
      scanned_at: '2026-12-27T06:15:00Z',
      items: [
        {
          node: 'Axis',
          target_type: 'docker',
          name: 'nginx-proxy',
          image_ref: 'jc21/nginx-proxy-manager',
          current_version: '2.17.1',
          latest_version: '2.17.1',
          outdated: false,
          skipped: false,
          broken_linkage: false,
          crit_count: 1,
          high_count: 2,
          critical_path: true,
        },
      ],
    },
    recent_tasks: [],
    scanning: false,
    scanning_nodes: [],
    ...overrides,
  });
  return render(
    <QueryClientProvider client={client}>
      <App />
    </QueryClientProvider>
  );
}

it('restores the last dashboard tab on a fresh mount and uses concise tab labels', () => {
  const initial = renderDashboard();
  expect(screen.getByRole('tab', { name: /^Docker\b/ })).toBeInTheDocument();
  expect(screen.getByRole('tab', { name: /^Packages\b/ })).toBeInTheDocument();
  expect(screen.getByRole('tab', { name: /^Task logs\b/ })).toBeInTheDocument();

  fireEvent.click(screen.getByRole('tab', { name: /^Daemons & OS\b/ }));
  initial.unmount();

  renderDashboard();
  expect(screen.getByRole('tab', { name: /^Daemons & OS\b/ })).toHaveAttribute(
    'aria-selected',
    'true'
  );
});

it('renders summary cards with prominent Last scan and hides repeated node badges on single-node filter', () => {
  renderDashboard();

  expect(screen.getByText('Vulnerabilities')).toBeInTheDocument();
  expect(screen.getByText('LTS / EoL Window')).toBeInTheDocument();
  expect(screen.getByText('Updates')).toBeInTheDocument();
  expect(screen.getByText('Last scan')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Vulnerability scanner details' })).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'LTS and EoL tracking details' })).toBeInTheDocument();

  const lastScanEl = document.getElementById('stat-last-scan');
  expect(lastScanEl).not.toHaveTextContent('Not yet run');

  const tbody = document.getElementById('items-tbody') as HTMLElement;
  expect(within(tbody).getByText('Axis')).toBeInTheDocument();

  // Filter to single node Axis -> repeated Axis badge in table rows hides while Critical path stays
  fireEvent.click(screen.getByRole('button', { name: /Axis\s*Hub/i }));
  expect(within(tbody).queryByText('Axis')).not.toBeInTheDocument();
  expect(within(tbody).getByText('Critical path')).toBeInTheDocument();
});
