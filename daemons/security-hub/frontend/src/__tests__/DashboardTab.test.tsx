import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import App from '../App';
import type { DashboardResponse, SessionResponse } from '../types';

afterEach(() => window.sessionStorage.clear());

function renderDashboard() {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData<SessionResponse>(['session'], { authenticated: true });
  client.setQueryData<DashboardResponse>(['dashboard'], {
    hub_node: 'Axis',
    nodes: [],
    scan: null,
    recent_tasks: [],
    scanning: false,
    scanning_nodes: [],
  });
  return render(
    <QueryClientProvider client={client}>
      <App />
    </QueryClientProvider>
  );
}

it('restores the last dashboard tab on a fresh mount', () => {
  const initial = renderDashboard();
  fireEvent.click(screen.getByRole('tab', { name: /Host Daemons/ }));
  initial.unmount();

  renderDashboard();
  expect(screen.getByRole('tab', { name: /Host Daemons/ })).toHaveAttribute(
    'aria-selected',
    'true'
  );
});
