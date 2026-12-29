import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ItemsTable } from '../components/ItemsTable';
import type { ManagedItem } from '../types';

afterEach(() => {
  cleanup();
});

const baseDockerItem: ManagedItem = {
  node: 'Axis',
  target_type: 'docker',
  name: 'authentik',
  image_ref: 'ghcr.io/goauthentik/server',
  current_version: '2026.2.0',
  current_digest: 'sha256:04a9d0835560b9719ab577275f84fe1f713298a1c1e2bdefa034b87f10e062e1',
  latest_version: '2026.4.1',
  available_tags: ['2026.3.0', '2026.4.1'],
  outdated: true,
  skipped: false,
  broken_linkage: false,
  crit_count: 0,
  high_count: 0,
  has_rollback: true,
  rollback_version: '2026.1.0',
  release_notes_url: 'https://github.com/goauthentik/authentik/releases',
};

describe('ItemsTable, ItemRow, and ItemActionsCell', () => {
  it('filters the current inventory by name, node, or image', () => {
    render(
      <ItemsTable
        items={[
          baseDockerItem,
          { ...baseDockerItem, node: 'Atlas', name: 'web', image_ref: 'nginx' },
        ]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );

    const filter = screen.getByRole('searchbox', { name: 'Filter components' });
    fireEvent.change(filter, { target: { value: '  ATLAS  ' } });
    expect(screen.getByText('web', { exact: true })).toBeInTheDocument();
    expect(screen.queryByText('authentik', { exact: true })).not.toBeInTheDocument();
    fireEvent.change(filter, { target: { value: 'GHCR.IO' } });
    expect(screen.getByText('authentik', { exact: true })).toBeInTheDocument();
    expect(screen.queryByText('web', { exact: true })).not.toBeInTheDocument();
    fireEvent.change(filter, { target: { value: 'absent' } });
    expect(screen.getByText('No components match this filter.')).toBeInTheDocument();
  });

  it('renders concise empty state placeholder when no items exist', () => {
    render(
      <ItemsTable
        items={[]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );

    expect(screen.getByText('No components found.')).toBeInTheDocument();
  });

  it('handles version selection, expandable digest, Update, Skip, Roll back, and release links', () => {
    const onSelectVersion = vi.fn();
    const onOpenUpdateModal = vi.fn();
    const onSkipItem = vi.fn();
    const onRollbackService = vi.fn();

    const { rerender } = render(
      <ItemsTable
        items={[baseDockerItem]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={onSelectVersion}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={onOpenUpdateModal}
        onSkipItem={onSkipItem}
        onUnskipItem={vi.fn()}
        onRollbackService={onRollbackService}
      />
    );

    // Digest starts collapsed and expands on demand
    expect(
      screen.queryByText('sha256:04a9d0835560b9719ab577275f84fe1f713298a1c1e2bdefa034b87f10e062e1')
    ).not.toBeInTheDocument();
    const digestBtn = screen.getByRole('button', { name: 'Digest' });
    expect(digestBtn).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(digestBtn);
    expect(digestBtn).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByText('sha256:04a9d0835560b9719ab577275f84fe1f713298a1c1e2bdefa034b87f10e062e1')
    ).toBeInTheDocument();

    const select = screen.getByLabelText('Target version for authentik') as HTMLSelectElement;
    expect(select.value).toBe('2026.4.1');
    expect(within(select).getByRole('option', { name: '2026.2.0 (current)' })).toHaveValue(
      '2026.2.0'
    );

    const initialReleaseLink = screen.getByRole('link', {
      name: 'Open release page for authentik 2026.4.1',
    });
    expect(initialReleaseLink).toHaveAttribute(
      'href',
      'https://github.com/goauthentik/authentik/releases/tag/version%2F2026.4.1'
    );

    fireEvent.change(select, { target: { value: '2026.3.0' } });
    expect(onSelectVersion).toHaveBeenCalledWith('Axis:docker:authentik', '2026.3.0');

    rerender(
      <ItemsTable
        items={[baseDockerItem]}
        hubNode="Axis"
        selectedVersions={{ 'Axis:docker:authentik': '2026.3.0' }}
        onSelectVersion={onSelectVersion}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={onOpenUpdateModal}
        onSkipItem={onSkipItem}
        onUnskipItem={vi.fn()}
        onRollbackService={onRollbackService}
      />
    );

    const updatedReleaseLink = screen.getByRole('link', {
      name: 'Open release page for authentik 2026.3.0',
    });
    expect(updatedReleaseLink).toHaveAttribute(
      'href',
      'https://github.com/goauthentik/authentik/releases/tag/version%2F2026.3.0'
    );

    const updateBtn = screen.getByRole('button', { name: 'Update' });
    expect(updateBtn).toHaveClass('btn-primary');
    fireEvent.click(updateBtn);
    expect(onOpenUpdateModal).toHaveBeenCalledWith(baseDockerItem, '2026.3.0');

    fireEvent.click(screen.getByRole('button', { name: 'Skip' }));
    expect(onSkipItem).toHaveBeenCalledWith(baseDockerItem, '2026.3.0');

    rerender(
      <ItemsTable
        items={[baseDockerItem]}
        hubNode="Axis"
        selectedVersions={{ 'Axis:docker:authentik': '2026.2.0' }}
        onSelectVersion={onSelectVersion}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={onOpenUpdateModal}
        onSkipItem={onSkipItem}
        onUnskipItem={vi.fn()}
        onRollbackService={onRollbackService}
      />
    );
    expect(screen.getByRole('button', { name: 'Skip' })).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Roll back to 2026.1.0' }));
    expect(onRollbackService).toHaveBeenCalledWith('Axis', 'authentik');

    const notesLink = screen.getByRole('link', { name: /Notes/i });
    expect(notesLink).toHaveAttribute('href', 'https://github.com/goauthentik/authentik/releases');
  });

  it('consolidates Release and Notes links when they point to the same destination and expands CVEs on demand', () => {
    const sameUrlDockerItem: ManagedItem = {
      ...baseDockerItem,
      name: 'postgres',
      image_ref: 'library/postgres',
      current_version: 'latest',
      latest_version: 'latest',
      available_tags: ['latest'],
      release_notes_url: 'https://www.postgresql.org/docs/release/',
      crit_count: 1,
      high_count: 1,
      vulnerabilities: [
        {
          id: 'CVE-2026-1001',
          severity: 'CRITICAL',
          summary: 'Auth bypass',
          url: 'https://osv.dev/vulnerability/CVE-2026-1001',
        },
        {
          id: 'CVE-2026-1002',
          severity: 'HIGH',
          summary: 'Unsafe link test',
          url: 'javascript:alert(1)',
        },
      ],
    };

    render(
      <ItemsTable
        items={[sameUrlDockerItem]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );

    const row = screen.getByText('postgres').closest('tr');
    if (!row) throw new Error('expected postgres row');

    // Release link is rendered while duplicate Notes link to the identical URL is hidden
    expect(
      within(row).getByRole('link', { name: 'Open release page for postgres latest' })
    ).toHaveAttribute('href', 'https://www.postgresql.org/docs/release/');
    expect(within(row).queryByRole('link', { name: /Notes/i })).not.toBeInTheDocument();

    // CVE severity counts are visible while individual CVE IDs expand on demand
    expect(within(row).getByText('1 critical · 1 high')).toBeInTheDocument();
    expect(within(row).queryByText('CVE-2026-1001')).not.toBeInTheDocument();

    fireEvent.click(within(row).getByRole('button', { name: 'CVEs (2)' }));
    const cveLink = within(row).getByRole('link', { name: /CVE-2026-1001/ });
    expect(cveLink).toHaveAttribute('href', 'https://osv.dev/vulnerability/CVE-2026-1001');
    expect(within(row).getByText('CVE-2026-1002')).toBeInTheDocument();
    expect(within(row).queryByRole('link', { name: /CVE-2026-1002/ })).not.toBeInTheDocument();
  });

  it('renders Update & fix danger button, Unskip action, and filters unsafe javascript: URLs', () => {
    const onOpenBrokenLinkage = vi.fn();
    const onOpenUpdateModal = vi.fn();
    const onUnskipItem = vi.fn();

    const brokenSkippedPkg: ManagedItem = {
      node: 'Axis',
      target_type: 'brew',
      name: 'ffmpeg',
      current_version: '7.0.1',
      latest_version: '7.1.0',
      outdated: true,
      skipped: true,
      skipped_version: '7.1.0',
      broken_linkage: true,
      linkage_details: 'Library not loaded: libdav1d.7.dylib',
      crit_count: 0,
      high_count: 0,
      release_notes_url: 'javascript:alert(document.cookie)',
    };

    render(
      <ItemsTable
        items={[brokenSkippedPkg]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={onOpenBrokenLinkage}
        onOpenUpdateModal={onOpenUpdateModal}
        onSkipItem={vi.fn()}
        onUnskipItem={onUnskipItem}
        onRollbackService={vi.fn()}
      />
    );

    const row = screen.getByText('ffmpeg').closest('tr');
    if (!row) throw new Error('expected ffmpeg table row');
    const upgradeBtn = within(row).getByRole('button', { name: 'Update & fix' });
    expect(upgradeBtn).toHaveClass('btn-danger');
    fireEvent.click(upgradeBtn);
    expect(onOpenUpdateModal).toHaveBeenCalledWith(brokenSkippedPkg, '7.1.0');

    expect(within(row).getByText('Skipped 7.1.0')).toBeInTheDocument();
    expect(within(row).queryByRole('button', { name: 'Skip' })).not.toBeInTheDocument();

    fireEvent.click(within(row).getByRole('button', { name: 'Unskip' }));
    expect(onUnskipItem).toHaveBeenCalledWith(brokenSkippedPkg);

    fireEvent.click(within(row).getByRole('button', { name: /Broken linkage/i }));
    expect(onOpenBrokenLinkage).toHaveBeenCalledWith(
      'ffmpeg',
      'Library not loaded: libdav1d.7.dylib'
    );

    // Unsafe javascript: scheme MUST NOT render an anchor
    expect(within(row).queryByRole('link', { name: /Notes/i })).not.toBeInTheDocument();
  });

  it('renders N/A for unavailable or unknown LTS / EoL status and Supported when supported', () => {
    const unknownEolItem: ManagedItem = {
      ...baseDockerItem,
      name: 'custom-app',
      eol: { status: 'unknown', message: 'EoL status unavailable' },
    };
    const supportedEolItem: ManagedItem = {
      ...baseDockerItem,
      name: 'postgres',
      eol: { status: 'supported', eol_date: '2029-11-14' },
    };

    render(
      <ItemsTable
        items={[baseDockerItem, unknownEolItem, supportedEolItem]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );

    const missingRow = screen.getByText('authentik').closest('tr');
    if (!missingRow) throw new Error('expected authentik table row');
    expect(within(missingRow).getByText('N/A')).toBeInTheDocument();
    expect(within(missingRow).getByText('LTS / EoL status unavailable')).toBeInTheDocument();

    const unknownRow = screen.getByText('custom-app').closest('tr');
    if (!unknownRow) throw new Error('expected custom-app table row');
    expect(within(unknownRow).getByText('N/A')).toBeInTheDocument();
    expect(within(unknownRow).getByText('EoL status unavailable')).toBeInTheDocument();

    const supportedRow = screen.getByText('postgres').closest('tr');
    if (!supportedRow) throw new Error('expected postgres table row');
    expect(within(supportedRow).getByText('Supported')).toBeInTheDocument();
    expect(within(supportedRow).getByText('Supported until 2029-11-14')).toBeInTheDocument();
  });

  it('expands scanned tags on demand and keeps a selected older alias when collapsed', () => {
    const item = {
      ...baseDockerItem,
      current_version: '2.17.0',
      latest_version: '2.18.0',
      default_tags: ['dev', '2.18.0', 'v2.18.0', '2.17.0'],
      available_tags: ['dev', '2.18.0', 'v2.18.0', '2.17.0', 'v2.16.0', '2.15.0'],
    };
    const onSelectVersion = vi.fn();
    const table = (selectedVersions: Record<string, string>) => (
      <ItemsTable
        items={[item]}
        hubNode="Axis"
        selectedVersions={selectedVersions}
        onSelectVersion={onSelectVersion}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );
    const { rerender } = render(table({}));
    const select = screen.getByLabelText('Target version for authentik');
    const options = () =>
      within(select)
        .getAllByRole('option')
        .map((o) => o.getAttribute('value'));
    const toggle = screen.getByRole('button', { name: 'Show older versions for authentik' });
    expect(options()).toEqual(item.default_tags);
    expect(select).toHaveValue('2.18.0');
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(options()).toEqual(item.available_tags);
    expect(onSelectVersion).not.toHaveBeenCalled();
    fireEvent.change(select, { target: { value: 'v2.16.0' } });
    expect(onSelectVersion).toHaveBeenCalledWith('Axis:docker:authentik', 'v2.16.0');
    rerender(table({ 'Axis:docker:authentik': 'v2.16.0' }));
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(options()).toEqual([...item.default_tags, 'v2.16.0']);
    expect(select).toHaveValue('v2.16.0');
  });

  it('hides the toggle while the only older version is selected', () => {
    const item = {
      ...baseDockerItem,
      available_tags: ['2026.4.1', '2026.2.0', '2026.1.0'],
      default_tags: ['2026.4.1', '2026.2.0'],
    };
    const table = (chosen: string) => (
      <ItemsTable
        items={[item]}
        hubNode="Axis"
        selectedVersions={{ 'Axis:docker:authentik': chosen }}
        onSelectVersion={vi.fn()}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );
    const { rerender } = render(table('2026.1.0'));
    expect(screen.getByLabelText('Target version for authentik')).toHaveValue('2026.1.0');
    expect(screen.queryByRole('button', { name: /older versions/i })).toBeNull();
    rerender(table('2026.4.1'));
    expect(screen.getByRole('button', { name: /show older versions/i })).toBeInTheDocument();
  });

  it.each(['docker.io/library/postgres', 'quay.io/org/app'])(
    'preserves newest-first registry order and the recommended target for %s',
    (imageRef) => {
      const onSelectVersion = vi.fn();
      const item = {
        ...baseDockerItem,
        name: 'database',
        image_ref: imageRef,
        current_version: '16.4-alpine',
        latest_version: '16.6-alpine',
        available_tags: ['dev', '16.6', '17.0-rc.1', '16.4-alpine', 'nightly', '16.6-alpine'],
      };
      render(
        <ItemsTable
          items={[item]}
          hubNode="Axis"
          selectedVersions={{}}
          onSelectVersion={onSelectVersion}
          onOpenBrokenLinkage={vi.fn()}
          onOpenUpdateModal={vi.fn()}
          onSkipItem={vi.fn()}
          onUnskipItem={vi.fn()}
          onRollbackService={vi.fn()}
        />
      );
      const select = screen.getByLabelText('Target version for database');
      expect(
        within(select)
          .getAllByRole('option')
          .map((option) => option.getAttribute('value'))
      ).toEqual(item.available_tags);
      expect(select).toHaveValue('16.6-alpine');
      for (const tag of ['17.0-rc.1', '16.6', 'dev', 'nightly']) {
        fireEvent.change(select, { target: { value: tag } });
        expect(onSelectVersion).toHaveBeenLastCalledWith('Axis:docker:database', tag);
      }
    }
  );

  it('displays resolved image version for floating GHCR tags without duplicating matching pinned tags', () => {
    const floatingGhcrItem: ManagedItem = {
      ...baseDockerItem,
      name: 'llm',
      image_ref: 'ghcr.io/open-webui/open-webui:main',
      current_version: 'main',
      resolved_version: 'v0.6.15',
      current_digest: 'sha256:abcdef1234567890',
      latest_version: 'v0.6.16',
      available_tags: ['main', 'v0.6.17-rc.1', 'v0.6.16', 'v0.6.15', 'dev'],
      outdated: true,
      has_rollback: false,
      release_notes_url: 'https://github.com/open-webui/open-webui/releases',
    };
    const pinnedGhcrItem: ManagedItem = {
      ...baseDockerItem,
      name: 'matter-hub',
      image_ref: 'ghcr.io/riddix/home-assistant-matter-hub:2.0.57',
      current_version: '2.0.57',
      resolved_version: 'v2.0.57',
      latest_version: '2.0.58',
      available_tags: ['2.0.58', '2.0.57'],
      outdated: true,
      has_rollback: false,
      release_notes_url: 'https://github.com/riddix/home-assistant-matter-hub/releases',
    };

    const onSelectVersion = vi.fn();
    render(
      <ItemsTable
        items={[floatingGhcrItem, pinnedGhcrItem]}
        hubNode="Axis"
        selectedVersions={{}}
        onSelectVersion={onSelectVersion}
        onOpenBrokenLinkage={vi.fn()}
        onOpenUpdateModal={vi.fn()}
        onSkipItem={vi.fn()}
        onUnskipItem={vi.fn()}
        onRollbackService={vi.fn()}
      />
    );

    const floatingRow = screen.getByText('llm').closest('tr');
    if (!floatingRow) throw new Error('expected llm table row');
    expect(within(floatingRow).getByText('main')).toBeInTheDocument();
    expect(within(floatingRow).getByTitle('Resolved image version: v0.6.15')).toHaveTextContent(
      'v0.6.15'
    );
    const digest = within(floatingRow).getByRole('button', { name: 'Digest' });
    expect(digest).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(digest);
    expect(within(floatingRow).getByText('sha256:abcdef1234567890')).toBeInTheDocument();
    expect(within(floatingRow).getByText('v0.6.15', { selector: 'span' })).toBeInTheDocument();

    const select = within(floatingRow).getByLabelText(
      'Target version for llm'
    ) as HTMLSelectElement;
    expect(select.value).toBe('main');
    expect(within(select).getByRole('option', { name: 'v0.6.16' })).toHaveValue('v0.6.16');

    for (const tag of ['v0.6.17-rc.1', 'dev']) {
      expect(within(select).getByRole('option', { name: tag })).toHaveValue(tag);
      fireEvent.change(select, { target: { value: tag } });
      expect(onSelectVersion).toHaveBeenLastCalledWith(expect.any(String), tag);
    }

    const pinnedRow = screen.getByText('matter-hub').closest('tr');
    if (!pinnedRow) throw new Error('expected matter-hub table row');
    expect(within(pinnedRow).getByText('2.0.57')).toBeInTheDocument();
    expect(within(pinnedRow).queryByTitle(/Resolved image version:/i)).not.toBeInTheDocument();
  });
});
