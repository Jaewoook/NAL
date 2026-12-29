import type { ManagedItem, PendingUpdateRequest, TabType } from '../types';

/**
 * Validates that an external link uses an HTTP/HTTPS URL scheme.
 */
export function isSafeHttpUrl(u?: string): boolean {
  return /^https?:\/\//i.test(String(u || '').trim());
}

/**
 * Determines whether a task ID represents a persisted DB task whose logs can be streamed via SSE.
 */
export function isStreamableScanTaskId(
  taskId: string | undefined,
  failedStreamTaskIds: Set<string>
): boolean {
  if (!taskId) return false;
  const id = String(taskId);
  if (id.startsWith('scan_') || id.startsWith('task_')) return false;
  return !failedStreamTaskIds.has(id);
}

/**
 * Checks case-insensitively whether a node name appears in the active scanning node list.
 */
export function isNodeScanningName(scanningNodes: string[], nodeName: string): boolean {
  const target = String(nodeName || '')
    .trim()
    .toLowerCase();
  if (!target) return false;
  return scanningNodes.some((n) => String(n).trim().toLowerCase() === target);
}

/**
 * Removes a node name (case-insensitively) from a scanning list, returning the same array reference if unchanged.
 */
export function removeScanningNodeName(scanningNodes: string[], nodeName: string): string[] {
  const target = String(nodeName || '')
    .trim()
    .toLowerCase();
  if (!target) return scanningNodes;
  const next = scanningNodes.filter((n) => String(n).trim().toLowerCase() !== target);
  return next.length === scanningNodes.length ? scanningNodes : next;
}

/**
 * Extracts the node name that finished scanning (or failed reachability) from a scan stream log line.
 */
export function parseCompletedScanNode(lineText: string, hubNode: string): string | null {
  if (/^\[Hub\] Scanned \d+ local\b/.test(lineText)) {
    return hubNode || 'local';
  }
  const m = lineText.match(/^\[([^\]]+)\] (?:Scanned \d+ remote\b|Remote agent unreachable\b)/);
  return m?.[1] ?? null;
}

/**
 * Returns the sort priority rank (lower is more severe) for items table ordering.
 */
export function getItemSortRank(item: ManagedItem): number {
  if (item.crit_count > 0 || item.broken_linkage || (item.eol && item.eol.status === 'expired')) {
    return 0;
  }
  if (item.high_count > 0 || (item.eol && item.eol.status === 'expiring_soon')) {
    return 1;
  }
  if (item.outdated) {
    return 2;
  }
  return 3;
}

/**
 * Builds a stable identifier key for an item across a node and target type.
 */
export function getItemKey(item: ManagedItem, hubNode: string): string {
  const nodeName = item.node || hubNode || 'local';
  return `${nodeName}:${item.target_type}:${item.name}`;
}

const FLOATING_DOCKER_TAGS = new Set(['latest', 'main', 'master', 'edge', 'stable']);
const PRERELEASE_CHANNELS = new Set([
  'nightly',
  'rc',
  'dev',
  'develop',
  'alpha',
  'beta',
  'pre',
  'preview',
  'canary',
  'snapshot',
  'experimental',
]);

export function isFloatingDockerTag(tag?: string): boolean {
  const lower = String(tag || '')
    .trim()
    .toLowerCase();
  return (
    FLOATING_DOCKER_TAGS.has(lower) || PRERELEASE_CHANNELS.has(lower) || lower.endsWith('-latest')
  );
}

// Keep the configured tag as the update target. The resolved version is display-only.
export function getDisplayResolvedVersion(item: ManagedItem): string | null {
  if (item.target_type !== 'docker' || !isFloatingDockerTag(item.current_version)) return null;
  const resolved = item.resolved_version?.trim();
  return resolved && !isFloatingDockerTag(resolved) ? resolved : null;
}

/**
 * Resolves available version tags and the effective selected target version for an item row.
 * Always ensures the item's current version is selectable so "(current)" is visible in the list,
 * and keeps floating Docker tags selected by default instead of silently pinning them.
 */
export function resolveTargetVersion(
  item: ManagedItem,
  chosenVersion?: string,
  showOlder = false
): { tags: string[]; selectedVer: string; hasOlder: boolean } {
  const rawTags =
    item.available_tags && item.available_tags.length > 0
      ? [...item.available_tags]
      : [item.latest_version || item.current_version];
  if (item.current_version && !rawTags.includes(item.current_version)) {
    rawTags.push(item.current_version);
  }
  const tags = Array.from(new Set(rawTags.filter(Boolean)));
  const preferCurrentFloating =
    item.target_type === 'docker' &&
    isFloatingDockerTag(item.current_version) &&
    tags.includes(item.current_version);
  const defaultVer = preferCurrentFloating
    ? item.current_version
    : tags.includes(item.latest_version)
      ? item.latest_version
      : tags[0] || '';
  const selectedVer = chosenVersion && tags.includes(chosenVersion) ? chosenVersion : defaultVer;
  // Resolve selection against the complete inventory first. Collapsing the
  // list must never silently change a manually chosen rollback target.
  if (item.target_type === 'docker' && item.default_tags?.length) {
    const visible = new Set([
      ...item.default_tags,
      item.current_version,
      item.latest_version,
      selectedVer,
    ]);
    return {
      tags: showOlder ? tags : tags.filter((tag) => visible.has(tag)),
      selectedVer,
      hasOlder: tags.some((tag) => !visible.has(tag)),
    };
  }
  return { tags, selectedVer, hasOlder: false };
}

/**
 * Formats a version dropdown option label, appending "(current)" for the active installed version.
 */
export function formatTargetVersionOptionLabel(tag: string, item: ManagedItem): string {
  if (item.current_version && tag === item.current_version) {
    return `${tag} (current)`;
  }
  return tag;
}

const DOCKER_TAG_FLAVOR_SUFFIX_RE =
  /-(?:linux|alpine|debian|ubuntu|bookworm|bullseye|trixie|jammy|focal|slim|arm64|amd64|armv7|musl|jre|jdk).*$/i;

const EXACT_NO_V_GITHUB_REPOS = new Set([
  'cloudflare/cloudflared',
  'home-assistant/core',
  'portainer/portainer',
]);

const PREFIXED_V_GITHUB_REPOS = new Set([
  'open-webui/open-webui',
  'nginxproxymanager/nginx-proxy-manager',
]);

/**
 * Resolves a safe HTTP(S) release page URL for the selected Docker image target version.
 */
export function getVersionReleaseUrl(item: ManagedItem, selectedVersion: string): string | null {
  if (item.target_type !== 'docker') return null;
  const baseUrl = String(item.release_notes_url || '').trim();
  if (!baseUrl || !isSafeHttpUrl(baseUrl)) return null;

  const rawTag = String(selectedVersion || '')
    .split('@')[0]
    .trim();
  if (!rawTag) return baseUrl;

  const isFloating = isFloatingDockerTag(rawTag);
  const cleanVer = rawTag.replace(DOCKER_TAG_FLAVOR_SUFFIX_RE, '');

  const ghMatch = baseUrl.match(/^https:\/\/github\.com\/([^/]+\/[^/]+)\/releases\/?$/i);
  if (ghMatch) {
    const repoPath = ghMatch[1];
    const repoLower = repoPath.toLowerCase();
    if (PRERELEASE_CHANNELS.has(rawTag.toLowerCase())) return baseUrl;
    if (isFloating) {
      return `https://github.com/${repoPath}/releases/latest`;
    }
    if (repoLower === 'goauthentik/authentik') {
      const normalized = cleanVer.replace(/^v/i, '');
      return `https://github.com/${repoPath}/releases/tag/version%2F${encodeURIComponent(normalized)}`;
    }
    if (EXACT_NO_V_GITHUB_REPOS.has(repoLower)) {
      return `https://github.com/${repoPath}/releases/tag/${encodeURIComponent(cleanVer.replace(/^v/i, ''))}`;
    }
    if (PREFIXED_V_GITHUB_REPOS.has(repoLower)) {
      const vTag = /^v/i.test(cleanVer) ? cleanVer : `v${cleanVer}`;
      return `https://github.com/${repoPath}/releases/tag/${encodeURIComponent(vTag)}`;
    }
    if (/^v\d/i.test(cleanVer)) {
      return `https://github.com/${repoPath}/releases/tag/${encodeURIComponent(cleanVer)}`;
    }
    return `https://github.com/${repoPath}/releases?q=${encodeURIComponent(cleanVer)}`;
  }

  if (/^https:\/\/www\.postgresql\.org\/docs\/release\/?$/i.test(baseUrl)) {
    if (!isFloating && /^\d+\.\d+(?:\.\d+)?$/.test(cleanVer)) {
      return `https://www.postgresql.org/docs/release/${encodeURIComponent(cleanVer)}/`;
    }
    return 'https://www.postgresql.org/docs/release/';
  }

  const dockerHubMatch = baseUrl.match(/^https:\/\/hub\.docker\.com\/(r\/.+?|_\/[^/]+)\/?$/i);
  if (dockerHubMatch) {
    const repoPath = dockerHubMatch[1];
    if (isFloating) {
      return `https://hub.docker.com/${repoPath}/tags`;
    }
    return `https://hub.docker.com/${repoPath}/tags?name=${encodeURIComponent(rawTag)}`;
  }

  return baseUrl;
}

/**
 * Checks whether a managed item belongs to a given dashboard inventory tab.
 */
export function matchesDashboardTab(item: ManagedItem, tab: Exclude<TabType, 'logs'>): boolean {
  if (tab === 'docker') return item.target_type === 'docker';
  if (tab === 'brew') return item.target_type === 'brew' || item.target_type === 'apt';
  return item.target_type === 'daemon' || item.target_type === 'macos';
}

/**
 * Returns true when an item supports hub-orchestrated remote/local updates.
 */
export function isItemUpdatable(item: ManagedItem): boolean {
  return item.target_type === 'docker' || item.target_type === 'brew' || item.target_type === 'apt';
}

/**
 * Builds the confirmation payload for triggering an update modal from a managed item row.
 */
export function buildPendingUpdateRequest(
  item: ManagedItem,
  targetVersion: string,
  hubNode: string
): PendingUpdateRequest {
  return {
    node: item.node || hubNode || 'local',
    target_type: item.target_type,
    target_name: item.name,
    current_version: item.current_version,
    target_version: targetVersion,
    broken_linkage: Boolean(item.broken_linkage),
    stateful: Boolean(item.stateful),
  };
}
