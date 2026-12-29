import { describe, expect, it } from 'vitest';
import {
  buildPendingUpdateRequest,
  formatTargetVersionOptionLabel,
  getDisplayResolvedVersion,
  getItemKey,
  getItemSortRank,
  getVersionReleaseUrl,
  isItemUpdatable,
  isNodeScanningName,
  isSafeHttpUrl,
  isStreamableScanTaskId,
  matchesDashboardTab,
  parseCompletedScanNode,
  removeScanningNodeName,
  resolveTargetVersion,
} from '../lib/domain';
import type { ManagedItem } from '../types';

describe('domain helpers', () => {
  it('validates safe HTTP/HTTPS URLs only', () => {
    expect(isSafeHttpUrl('https://github.com/org/repo/releases')).toBe(true);
    expect(isSafeHttpUrl('http://192.168.1.50:10247')).toBe(true);
    expect(isSafeHttpUrl('javascript:alert(1)')).toBe(false);
    expect(isSafeHttpUrl('data:text/html,hi')).toBe(false);
    expect(isSafeHttpUrl('')).toBe(false);
  });

  it('identifies streamable scan task IDs', () => {
    const failed = new Set<string>(['42']);
    expect(isStreamableScanTaskId('101', failed)).toBe(true);
    expect(isStreamableScanTaskId('42', failed)).toBe(false);
    expect(isStreamableScanTaskId('scan_12345', failed)).toBe(false);
    expect(isStreamableScanTaskId('task_12345', failed)).toBe(false);
    expect(isStreamableScanTaskId('', failed)).toBe(false);
  });

  it('tracks and removes scanning node names case-insensitively', () => {
    const active = ['Axis', 'Atlas'];
    expect(isNodeScanningName(active, 'atlas')).toBe(true);
    expect(isNodeScanningName(active, 'Aegis')).toBe(false);

    const after = removeScanningNodeName(active, 'ATLAS');
    expect(after).toEqual(['Axis']);
    expect(removeScanningNodeName(after, 'unknown')).toBe(after);
  });

  it('parses completed or unreachable scan node names from log lines', () => {
    expect(parseCompletedScanNode('[Hub] Scanned 18 local packages', 'Axis')).toBe('Axis');
    expect(parseCompletedScanNode('[Hub] Scanned 0 local packages', '')).toBe('local');
    expect(parseCompletedScanNode('[Atlas] Scanned 12 remote packages', 'Axis')).toBe('Atlas');
    expect(
      parseCompletedScanNode('[Aegis] Remote agent unreachable: connection refused', 'Axis')
    ).toBe('Aegis');
    expect(parseCompletedScanNode('[Hub] Starting local inventory...', 'Axis')).toBeNull();
    expect(parseCompletedScanNode('[Atlas] Querying Trivy CVEs...', 'Axis')).toBeNull();
  });

  it('keeps the selected tag when collapsing older Docker versions', () => {
    const item: ManagedItem = {
      target_type: 'docker',
      name: 'app',
      current_version: 'latest',
      latest_version: '2.0',
      available_tags: ['dev', '1.0', '2.0', 'v2.0', 'latest', 'old'],
      default_tags: ['dev', '2.0', 'v2.0', 'latest'],
      outdated: false,
      skipped: false,
      broken_linkage: false,
      crit_count: 0,
      high_count: 0,
    };
    expect(resolveTargetVersion(item)).toEqual({
      tags: item.default_tags,
      selectedVer: 'latest',
      hasOlder: true,
    });
    expect(resolveTargetVersion(item, '1.0')).toEqual({
      tags: ['dev', '1.0', '2.0', 'v2.0', 'latest'],
      selectedVer: '1.0',
      hasOlder: true,
    });
    const oneOlder = { ...item, available_tags: item.available_tags?.slice(0, -1) };
    expect(resolveTargetVersion(oneOlder).hasOlder).toBe(true);
    for (const expanded of [false, true]) {
      expect(resolveTargetVersion(oneOlder, '1.0', expanded)).toEqual({
        tags: oneOlder.available_tags,
        selectedVer: '1.0',
        hasOlder: false,
      });
    }
    expect(resolveTargetVersion(item, 'missing').selectedVer).toBe('latest');
    expect(resolveTargetVersion(item, '1.0', true).tags).toEqual(item.available_tags);
    expect(resolveTargetVersion({ ...item, target_type: 'brew' }).tags).toEqual(
      item.available_tags
    );
  });

  it('sorts items by severity rank, computes keys, and resolves target version defaults', () => {
    const base: ManagedItem = {
      target_type: 'docker',
      name: 'svc',
      current_version: '1.0',
      latest_version: '1.2',
      available_tags: ['1.1', '1.2'],
      outdated: false,
      skipped: false,
      broken_linkage: false,
      crit_count: 0,
      high_count: 0,
    };

    expect(getItemKey(base, 'Axis')).toBe('Axis:docker:svc');
    expect(getItemKey({ ...base, node: 'Atlas' }, 'Axis')).toBe('Atlas:docker:svc');

    expect(getItemSortRank({ ...base, crit_count: 1 })).toBe(0);
    expect(getItemSortRank({ ...base, broken_linkage: true })).toBe(0);
    expect(getItemSortRank({ ...base, eol: { status: 'expired' } })).toBe(0);
    expect(getItemSortRank({ ...base, high_count: 2 })).toBe(1);
    expect(getItemSortRank({ ...base, eol: { status: 'expiring_soon' } })).toBe(1);
    expect(getItemSortRank({ ...base, outdated: true })).toBe(2);
    expect(getItemSortRank(base)).toBe(3);

    expect(resolveTargetVersion(base)).toEqual({
      tags: ['1.1', '1.2', '1.0'],
      hasOlder: false,
      selectedVer: '1.2',
    });
    expect(resolveTargetVersion(base, '1.1')).toEqual({
      tags: ['1.1', '1.2', '1.0'],
      hasOlder: false,
      selectedVer: '1.1',
    });
    expect(resolveTargetVersion(base, 'stale-tag')).toEqual({
      tags: ['1.1', '1.2', '1.0'],
      hasOlder: false,
      selectedVer: '1.2',
    });

    const dev = { ...base, current_version: 'dev', available_tags: ['1.2', 'dev', '1.3-rc.1'] };
    expect(resolveTargetVersion(dev).selectedVer).toBe('dev');
    expect(resolveTargetVersion(dev, '1.3-rc.1').selectedVer).toBe('1.3-rc.1');
    expect(buildPendingUpdateRequest(dev, '1.3-rc.1', 'Axis')).toMatchObject({
      target_version: '1.3-rc.1',
    });

    const releases = 'https://github.com/open-webui/open-webui/releases';
    const devImage = { ...dev, release_notes_url: releases };
    expect(getVersionReleaseUrl(devImage, 'dev')).toBe(releases);
    expect(getVersionReleaseUrl(devImage, '1.3-rc.1')).toBe(`${releases}/tag/v1.3-rc.1`);

    expect(formatTargetVersionOptionLabel('1.0', base)).toBe('1.0 (current)');
    expect(formatTargetVersionOptionLabel('1.2', base)).toBe('1.2');

    expect(
      getDisplayResolvedVersion({
        ...base,
        current_version: 'main',
        resolved_version: 'v0.6.15',
      })
    ).toBe('v0.6.15');
    expect(
      getDisplayResolvedVersion({
        ...base,
        current_version: 'main-latest',
        resolved_version: '1.80.0',
      })
    ).toBe('1.80.0');
    expect(
      getDisplayResolvedVersion({
        ...base,
        current_version: '2.0.57',
        resolved_version: 'v2.0.57',
      })
    ).toBeNull();
    expect(getDisplayResolvedVersion(base)).toBeNull();
    expect(
      getDisplayResolvedVersion({ ...base, current_version: 'main', resolved_version: 'latest' })
    ).toBeNull();
    const floating = { ...base, current_version: 'main', resolved_version: '1.0.0' };
    expect(buildPendingUpdateRequest(floating, '1.2', 'Axis')).toMatchObject({
      current_version: 'main',
      target_version: '1.2',
    });

    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://github.com/goauthentik/authentik/releases' },
        '2026.8.7'
      )
    ).toBe('https://github.com/goauthentik/authentik/releases/tag/version%2F2026.8.7');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://github.com/goauthentik/authentik/releases' },
        'latest'
      )
    ).toBe('https://github.com/goauthentik/authentik/releases/latest');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://github.com/portainer/portainer/releases' },
        '2.43.0-linux-arm64-alpine'
      )
    ).toBe('https://github.com/portainer/portainer/releases/tag/2.43.0');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://github.com/open-webui/open-webui/releases' },
        '0.6.5'
      )
    ).toBe('https://github.com/open-webui/open-webui/releases/tag/v0.6.5');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://www.postgresql.org/docs/release/' },
        '16.6-alpine'
      )
    ).toBe('https://www.postgresql.org/docs/release/16.6/');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://github.com/org/custom/releases' },
        '2.3.1'
      )
    ).toBe('https://github.com/org/custom/releases?q=2.3.1');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://hub.docker.com/r/org/app' },
        '1.4.0'
      )
    ).toBe('https://hub.docker.com/r/org/app/tags?name=1.4.0');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://www.postgresql.org/docs/release/' },
        '9.6.24-alpine'
      )
    ).toBe('https://www.postgresql.org/docs/release/9.6.24/');
    expect(
      getVersionReleaseUrl(
        { ...base, release_notes_url: 'https://hub.docker.com/_/redis' },
        '7.4-alpine'
      )
    ).toBe('https://hub.docker.com/_/redis/tags?name=7.4-alpine');
    expect(
      resolveTargetVersion({
        ...base,
        current_version: 'latest',
        latest_version: '2026.10.2',
        available_tags: ['latest', '2026.10.2'],
      })
    ).toEqual({
      tags: ['latest', '2026.10.2'],
      hasOlder: false,
      selectedVer: 'latest',
    });
    expect(
      getVersionReleaseUrl(
        { ...base, target_type: 'brew', release_notes_url: 'https://brew.sh' },
        '1.0'
      )
    ).toBeNull();

    expect(matchesDashboardTab(base, 'docker')).toBe(true);
    expect(matchesDashboardTab(base, 'brew')).toBe(false);
    expect(matchesDashboardTab({ ...base, target_type: 'apt' }, 'brew')).toBe(true);
    expect(matchesDashboardTab({ ...base, target_type: 'macos' }, 'daemons')).toBe(true);

    expect(isItemUpdatable(base)).toBe(true);
    expect(isItemUpdatable({ ...base, target_type: 'daemon', name: 'server-monitor' })).toBe(false);
    expect(isItemUpdatable({ ...base, target_type: 'daemon', name: 'ollama' })).toBe(false);
    expect(isItemUpdatable({ ...base, target_type: 'macos' })).toBe(false);

    expect(buildPendingUpdateRequest(base, '1.2', 'Axis')).toEqual({
      node: 'Axis',
      target_type: 'docker',
      target_name: 'svc',
      current_version: '1.0',
      target_version: '1.2',
      broken_linkage: false,
      stateful: false,
    });
  });
});
