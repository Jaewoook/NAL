import { LRUCache } from 'lru-cache';
import type { GuestPolicy } from '../config/config.js';

export type { QuotaSnapshot, QuotaTier } from '../shared/contracts.js';
import type { QuotaSnapshot, QuotaTier } from '../shared/contracts.js';

export interface ChatQuotaDecision {
  tier: QuotaTier;
  burstLimited: boolean;
  retryAfterSeconds: number;
  resetAt: string | null;
  snapshot: QuotaSnapshot;
}

interface Bucket {
  chats: number[];
  burst: number[];
  sessionAttempts: number[];
  webSearches: number[];
  imageUploads: number[];
  imageGens: number[];
}

const BURST_WINDOW_MS = 60_000;
const SESSION_RATE_LIMIT_PER_MIN = 20;
const GLOBAL_SEARCH_WINDOW_MS = 600_000;

function createBucket(): Bucket {
  return {
    chats: [],
    burst: [],
    sessionAttempts: [],
    webSearches: [],
    imageUploads: [],
    imageGens: [],
  };
}

function pruneTimestamps(timestamps: number[], cutoffMs: number): void {
  let keepFrom = 0;
  while (keepFrom < timestamps.length && (timestamps[keepFrom] ?? 0) <= cutoffMs) {
    keepFrom++;
  }
  if (keepFrom > 0) {
    timestamps.splice(0, keepFrom);
  }
}

class ConcurrencyGate {
  private active = 0;
  private readonly max: number;

  constructor(max: number) {
    this.max = max;
  }

  acquire(): (() => void) | null {
    if (this.active >= this.max) {
      return null;
    }
    this.active += 1;
    let released = false;
    return () => {
      if (!released) {
        released = true;
        this.active = Math.max(0, this.active - 1);
      }
    };
  }
}

export class QuotaTracker {
  private readonly policy: GuestPolicy;
  private readonly windowMs: number;
  private readonly guestBuckets: LRUCache<string, Bucket>;
  private readonly ipBuckets: LRUCache<string, Bucket>;
  private readonly globalWebSearches: number[] = [];
  private readonly chatGate: ConcurrencyGate;
  private readonly imageGenGate: ConcurrencyGate;

  constructor(policy: GuestPolicy, maxBuckets = 10_000) {
    this.policy = policy;
    this.windowMs = policy.window_seconds * 1000;
    this.guestBuckets = new LRUCache<string, Bucket>({ max: maxBuckets });
    this.ipBuckets = new LRUCache<string, Bucket>({ max: maxBuckets });
    this.chatGate = new ConcurrencyGate(policy.global_max_concurrent_chats);
    this.imageGenGate = new ConcurrencyGate(policy.image_gen.global_max_concurrent);
  }

  private getOrCreate(cache: LRUCache<string, Bucket>, key: string): Bucket {
    const existing = cache.get(key);
    if (existing !== undefined) {
      return existing;
    }
    const created = createBucket();
    cache.set(key, created);
    return created;
  }

  private pruneBucket(bucket: Bucket, nowMs: number): void {
    const windowCutoff = nowMs - this.windowMs;
    pruneTimestamps(bucket.chats, windowCutoff);
    pruneTimestamps(bucket.webSearches, windowCutoff);
    pruneTimestamps(bucket.imageUploads, windowCutoff);
    pruneTimestamps(bucket.imageGens, windowCutoff);
    pruneTimestamps(bucket.burst, nowMs - BURST_WINDOW_MS);
    pruneTimestamps(bucket.sessionAttempts, nowMs - BURST_WINDOW_MS);
  }

  private computeTier(guestChats: number, ipChats: number): QuotaTier {
    const mult = this.policy.ip_quota_multiplier;
    const guestTier1 = this.policy.tier1.max_messages;
    const guestTotal = guestTier1 + this.policy.tier2.max_messages;
    const ipTier1 = guestTier1 * mult;
    const ipTotal = guestTotal * mult;

    if (guestChats >= guestTotal || ipChats >= ipTotal) {
      return 'exhausted';
    }
    if (guestChats >= guestTier1 || ipChats >= ipTier1) {
      return 'fallback';
    }
    return 'standard';
  }

  private earliestResetMs(guestList: number[], ipList: number[], windowMs: number): number | null {
    const gFirst = guestList[0];
    const iFirst = ipList[0];
    if (gFirst === undefined && iFirst === undefined) {
      return null;
    }
    if (gFirst === undefined) {
      return (iFirst ?? 0) + windowMs;
    }
    if (iFirst === undefined) {
      return gFirst + windowMs;
    }
    return Math.min(gFirst, iFirst) + windowMs;
  }

  private buildSnapshot(
    guest: Bucket | undefined,
    ip: Bucket | undefined,
    nowMs: number
  ): QuotaSnapshot {
    if (guest) {
      this.pruneBucket(guest, nowMs);
    }
    if (ip) {
      this.pruneBucket(ip, nowMs);
    }

    const mult = this.policy.ip_quota_multiplier;
    const guestChats = guest?.chats.length ?? 0;
    const ipChats = ip?.chats.length ?? 0;

    const tier1Limit = this.policy.tier1.max_messages;
    const tier2Limit = this.policy.tier2.max_messages;
    const totalLimit = tier1Limit + tier2Limit;
    const ipTier1Limit = tier1Limit * mult;
    const ipTotalLimit = totalLimit * mult;

    const tier1Remaining = Math.max(0, Math.min(tier1Limit - guestChats, ipTier1Limit - ipChats));
    const totalRemaining = Math.max(0, Math.min(totalLimit - guestChats, ipTotalLimit - ipChats));
    const tier2Remaining = Math.max(0, Math.min(tier2Limit, totalRemaining - tier1Remaining));

    const wsLimit = this.policy.web_search.max_per_window;
    const wsRemaining = Math.max(
      0,
      Math.min(
        wsLimit - (guest?.webSearches.length ?? 0),
        wsLimit * mult - (ip?.webSearches.length ?? 0)
      )
    );

    const imgUploadLimit = this.policy.image_upload.max_per_window;
    const imgUploadRemaining = Math.max(
      0,
      Math.min(
        imgUploadLimit - (guest?.imageUploads.length ?? 0),
        imgUploadLimit * mult - (ip?.imageUploads.length ?? 0)
      )
    );

    const imgGenLimit = this.policy.image_gen.max_per_window;
    const imgGenRemaining = Math.max(
      0,
      Math.min(
        imgGenLimit - (guest?.imageGens.length ?? 0),
        imgGenLimit * mult - (ip?.imageGens.length ?? 0)
      )
    );

    const resetMs = this.earliestResetMs(guest?.chats ?? [], ip?.chats ?? [], this.windowMs);

    return {
      tier: this.computeTier(guestChats, ipChats),
      window_seconds: this.policy.window_seconds,
      tier1_remaining: tier1Remaining,
      tier1_limit: tier1Limit,
      tier2_remaining: tier2Remaining,
      tier2_limit: tier2Limit,
      web_search_remaining: wsRemaining,
      web_search_limit: wsLimit,
      image_upload_remaining: imgUploadRemaining,
      image_upload_limit: imgUploadLimit,
      image_gen_remaining: imgGenRemaining,
      image_gen_limit: imgGenLimit,
      reset_at: resetMs !== null ? new Date(resetMs).toISOString() : null,
    };
  }

  getSnapshot(guestId: string, clientIp: string, nowMs: number): QuotaSnapshot {
    return this.buildSnapshot(
      this.guestBuckets.peek(guestId),
      this.ipBuckets.peek(clientIp),
      nowMs
    );
  }

  consumeSessionAttempt(
    clientIp: string,
    nowMs: number
  ): { allowed: boolean; retryAfterSeconds: number } {
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    this.pruneBucket(ip, nowMs);
    if (ip.sessionAttempts.length >= SESSION_RATE_LIMIT_PER_MIN) {
      const oldest = ip.sessionAttempts[0] ?? nowMs;
      return {
        allowed: false,
        retryAfterSeconds: Math.max(1, Math.ceil((oldest + BURST_WINDOW_MS - nowMs) / 1000)),
      };
    }
    ip.sessionAttempts.push(nowMs);
    return { allowed: true, retryAfterSeconds: 0 };
  }

  /** Remove one occurrence of `timestampMs` from `list` (no-op if not present). */
  private removeTimestamp(list: number[], timestampMs: number): void {
    const idx = list.indexOf(timestampMs);
    if (idx !== -1) {
      list.splice(idx, 1);
    }
  }

  /**
   * Shared allow/deny evaluation for chat decisions. Pure: it only reads and
   * prunes the (already-resolved) buckets, never records new activity.
   */
  private evaluateChatDecision(
    guest: Bucket | undefined,
    ip: Bucket | undefined,
    nowMs: number
  ): ChatQuotaDecision {
    if (guest) {
      this.pruneBucket(guest, nowMs);
    }
    if (ip) {
      this.pruneBucket(ip, nowMs);
    }

    const mult = this.policy.ip_quota_multiplier;
    const guestBurstExceeded = (guest?.burst.length ?? 0) >= this.policy.burst_rpm;
    const ipBurstExceeded = (ip?.burst.length ?? 0) >= this.policy.burst_rpm * mult;
    const snapshot = this.buildSnapshot(guest, ip, nowMs);

    if (guestBurstExceeded || ipBurstExceeded) {
      const oldestBurst = guestBurstExceeded ? guest?.burst[0] : ip?.burst[0];
      const retryMs = Math.max(1000, (oldestBurst ?? nowMs) + BURST_WINDOW_MS - nowMs);
      return {
        tier: snapshot.tier,
        burstLimited: true,
        retryAfterSeconds: Math.ceil(retryMs / 1000),
        resetAt: snapshot.reset_at,
        snapshot,
      };
    }

    if (snapshot.tier === 'exhausted') {
      const guestTotal = this.policy.tier1.max_messages + this.policy.tier2.max_messages;
      const guestExhausted = (guest?.chats.length ?? 0) >= guestTotal;
      const blockingOldest = guestExhausted ? guest?.chats[0] : ip?.chats[0];
      const resetMs = (blockingOldest ?? nowMs) + this.windowMs;
      return {
        tier: 'exhausted',
        burstLimited: false,
        retryAfterSeconds: Math.max(1, Math.ceil((resetMs - nowMs) / 1000)),
        resetAt: new Date(resetMs).toISOString(),
        snapshot,
      };
    }

    return {
      tier: snapshot.tier,
      burstLimited: false,
      retryAfterSeconds: 0,
      resetAt: snapshot.reset_at,
      snapshot,
    };
  }

  checkChatAllowed(guestId: string, clientIp: string, nowMs: number): ChatQuotaDecision {
    return this.evaluateChatDecision(
      this.guestBuckets.peek(guestId),
      this.ipBuckets.peek(clientIp),
      nowMs
    );
  }

  consumeChat(guestId: string, clientIp: string, nowMs: number): ChatQuotaDecision {
    const guest = this.getOrCreate(this.guestBuckets, guestId);
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    const decision = this.evaluateChatDecision(guest, ip, nowMs);
    if (decision.burstLimited || decision.tier === 'exhausted') {
      return decision;
    }

    guest.chats.push(nowMs);
    guest.burst.push(nowMs);
    ip.chats.push(nowMs);
    ip.burst.push(nowMs);

    const postSnapshot = this.buildSnapshot(guest, ip, nowMs);
    return {
      tier: decision.tier,
      burstLimited: false,
      retryAfterSeconds: 0,
      resetAt: postSnapshot.reset_at,
      snapshot: postSnapshot,
    };
  }

  /**
   * Enforce only the per-minute burst budget (e.g. image generation, which has
   * its own separate 3-hour allowance) without consuming a chat slot.
   */
  consumeBurst(
    guestId: string,
    clientIp: string,
    nowMs: number
  ): { allowed: boolean; retryAfterSeconds: number; snapshot: QuotaSnapshot } {
    const guest = this.getOrCreate(this.guestBuckets, guestId);
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    this.pruneBucket(guest, nowMs);
    this.pruneBucket(ip, nowMs);

    const mult = this.policy.ip_quota_multiplier;
    const guestBurstExceeded = guest.burst.length >= this.policy.burst_rpm;
    const ipBurstExceeded = ip.burst.length >= this.policy.burst_rpm * mult;

    if (guestBurstExceeded || ipBurstExceeded) {
      const oldestBurst = guestBurstExceeded ? guest.burst[0] : ip.burst[0];
      const retryMs = Math.max(1000, (oldestBurst ?? nowMs) + BURST_WINDOW_MS - nowMs);
      return {
        allowed: false,
        retryAfterSeconds: Math.ceil(retryMs / 1000),
        snapshot: this.buildSnapshot(guest, ip, nowMs),
      };
    }

    guest.burst.push(nowMs);
    ip.burst.push(nowMs);
    return { allowed: true, retryAfterSeconds: 0, snapshot: this.buildSnapshot(guest, ip, nowMs) };
  }

  /**
   * Undo a consumed chat when the upstream request failed (5xx / network error)
   * so the visitor's 3-hour allowance isn't burned by gateway-side failures.
   * The burst entry is intentionally left intact to keep anti-flood pacing.
   */
  refundChat(guestId: string, clientIp: string, timestampMs: number): void {
    const guest = this.guestBuckets.peek(guestId);
    const ip = this.ipBuckets.peek(clientIp);
    if (guest) {
      this.removeTimestamp(guest.chats, timestampMs);
    }
    if (ip) {
      this.removeTimestamp(ip.chats, timestampMs);
    }
  }

  /** Undo a consumed image generation on upstream failure. */
  refundImageGen(guestId: string, clientIp: string, timestampMs: number): void {
    const guest = this.guestBuckets.peek(guestId);
    const ip = this.ipBuckets.peek(clientIp);
    if (guest) {
      this.removeTimestamp(guest.imageGens, timestampMs);
    }
    if (ip) {
      this.removeTimestamp(ip.imageGens, timestampMs);
    }
  }

  consumeWebSearch(
    guestId: string,
    clientIp: string,
    nowMs: number
  ): { allowed: boolean; globalLimited: boolean; resetAt: string | null } {
    pruneTimestamps(this.globalWebSearches, nowMs - GLOBAL_SEARCH_WINDOW_MS);
    if (this.globalWebSearches.length >= this.policy.web_search.global_max_per_10m) {
      const oldest = this.globalWebSearches[0] ?? nowMs;
      return {
        allowed: false,
        globalLimited: true,
        resetAt: new Date(oldest + GLOBAL_SEARCH_WINDOW_MS).toISOString(),
      };
    }

    const guest = this.getOrCreate(this.guestBuckets, guestId);
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    this.pruneBucket(guest, nowMs);
    this.pruneBucket(ip, nowMs);

    const limit = this.policy.web_search.max_per_window;
    const ipLimit = limit * this.policy.ip_quota_multiplier;
    if (guest.webSearches.length >= limit || ip.webSearches.length >= ipLimit) {
      const resetMs = this.earliestResetMs(guest.webSearches, ip.webSearches, this.windowMs);
      return {
        allowed: false,
        globalLimited: false,
        resetAt: resetMs !== null ? new Date(resetMs).toISOString() : null,
      };
    }

    guest.webSearches.push(nowMs);
    ip.webSearches.push(nowMs);
    this.globalWebSearches.push(nowMs);
    return { allowed: true, globalLimited: false, resetAt: null };
  }

  consumeImageUpload(
    guestId: string,
    clientIp: string,
    nowMs: number
  ): { allowed: boolean; resetAt: string | null } {
    const guest = this.getOrCreate(this.guestBuckets, guestId);
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    this.pruneBucket(guest, nowMs);
    this.pruneBucket(ip, nowMs);

    const limit = this.policy.image_upload.max_per_window;
    const ipLimit = limit * this.policy.ip_quota_multiplier;
    if (guest.imageUploads.length >= limit || ip.imageUploads.length >= ipLimit) {
      const resetMs = this.earliestResetMs(guest.imageUploads, ip.imageUploads, this.windowMs);
      return {
        allowed: false,
        resetAt: resetMs !== null ? new Date(resetMs).toISOString() : null,
      };
    }

    guest.imageUploads.push(nowMs);
    ip.imageUploads.push(nowMs);
    return { allowed: true, resetAt: null };
  }

  consumeImageGen(
    guestId: string,
    clientIp: string,
    nowMs: number
  ): { allowed: boolean; resetAt: string | null } {
    const guest = this.getOrCreate(this.guestBuckets, guestId);
    const ip = this.getOrCreate(this.ipBuckets, clientIp);
    this.pruneBucket(guest, nowMs);
    this.pruneBucket(ip, nowMs);

    const limit = this.policy.image_gen.max_per_window;
    const ipLimit = limit * this.policy.ip_quota_multiplier;
    if (guest.imageGens.length >= limit || ip.imageGens.length >= ipLimit) {
      const resetMs = this.earliestResetMs(guest.imageGens, ip.imageGens, this.windowMs);
      return {
        allowed: false,
        resetAt: resetMs !== null ? new Date(resetMs).toISOString() : null,
      };
    }

    guest.imageGens.push(nowMs);
    ip.imageGens.push(nowMs);
    return { allowed: true, resetAt: null };
  }

  acquireChatSlot(): (() => void) | null {
    return this.chatGate.acquire();
  }

  acquireImageGenSlot(): (() => void) | null {
    return this.imageGenGate.acquire();
  }

  getBucketCounts(): { guests: number; ips: number } {
    return {
      guests: this.guestBuckets.size,
      ips: this.ipBuckets.size,
    };
  }
}
