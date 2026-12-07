import { describe, expect, it } from 'vitest';
import type { GuestPolicy } from '../config/config.js';
import { QuotaTracker } from './tracker.js';

const basePolicy: GuestPolicy = {
  window_seconds: 10800,
  ip_quota_multiplier: 2,
  burst_rpm: 4,
  global_max_concurrent_chats: 3,
  main_models: [
    { id: 'Qwen 3.8 Flash Next (4Bit)', display_name: 'Qwen 3.8 Flash Next', supports_vision: true },
  ],
  fallback_model: { id: 'Qwen 4 35B A3B (4Bit)', disable_thinking: true },
  tier1: { max_messages: 12, max_tokens: 2048, max_context_messages: 10, max_context_chars: 16000 },
  tier2: { max_messages: 18, max_tokens: 1024, max_context_messages: 6, max_context_chars: 8000 },
  web_search: {
    enabled: true,
    max_per_window: 5,
    global_max_per_10m: 15,
    max_results: 5,
    searxng_url: 'http://searxng:8080/search',
  },
  image_upload: {
    enabled: true,
    max_per_window: 5,
    max_bytes: 5242880,
    max_dimension: 1024,
    max_source_pixels: 4096,
  },
  image_gen: {
    enabled: false,
    model: '',
    max_per_window: 3,
    global_max_concurrent: 1,
    max_prompt_chars: 500,
  },
};

describe('QuotaTracker', () => {
  it('enforces 3-tier rolling ladder and restores after 3-hour window expires', () => {
    const tracker = new QuotaTracker(basePolicy);
    let now = 1_700_000_000_000;

    for (let i = 0; i < 12; i++) {
      now += 61_000;
      const d = tracker.consumeChat('g1', '203.0.113.1', now);
      expect(d.burstLimited).toBe(false);
      expect(d.tier).toBe('standard');
    }

    for (let i = 0; i < 18; i++) {
      now += 61_000;
      const d = tracker.consumeChat('g1', '203.0.113.1', now);
      expect(d.burstLimited).toBe(false);
      expect(d.tier).toBe('fallback');
    }

    now += 61_000;
    const exhausted = tracker.consumeChat('g1', '203.0.113.1', now);
    expect(exhausted.tier).toBe('exhausted');
    expect(exhausted.retryAfterSeconds).toBeGreaterThan(0);
    expect(exhausted.resetAt).not.toBeNull();

    // Advance past first chat's 3-hour rolling window
    const afterExpiry = tracker.consumeChat('g1', '203.0.113.1', now + 10_800_000 + 1);
    expect(afterExpiry.tier).toBe('standard');
    expect(afterExpiry.snapshot.tier1_remaining).toBe(11);
  });

  it('enforces dual-key 2x IP ceiling so cookie clearing cannot bypass quotas', () => {
    const tracker = new QuotaTracker(basePolicy);
    let now = 1_700_000_000_000;

    // Guest A and Guest B on same IP each get 12 Tier 1 messages (24 total = 2x IP ceiling)
    for (let i = 0; i < 12; i++) {
      now += 61_000;
      expect(tracker.consumeChat('guestA', '198.51.100.10', now).tier).toBe('standard');
      expect(tracker.consumeChat('guestB', '198.51.100.10', now).tier).toBe('standard');
    }

    // Fresh cookie (Guest C) on the same IP immediately enters fallback
    now += 61_000;
    const guestC = tracker.consumeChat('guestC', '198.51.100.10', now);
    expect(guestC.tier).toBe('fallback');
    expect(guestC.snapshot.tier1_remaining).toBe(0);
  });

  it('enforces per-visitor burst RPM without consuming a chat slot', () => {
    const tracker = new QuotaTracker(basePolicy);
    const t0 = 1_700_000_000_000;

    for (let i = 0; i < 4; i++) {
      expect(tracker.consumeChat('g1', '203.0.113.5', t0 + i * 1000).burstLimited).toBe(false);
    }

    const blocked = tracker.consumeChat('g1', '203.0.113.5', t0 + 5000);
    expect(blocked.burstLimited).toBe(true);
    expect(blocked.retryAfterSeconds).toBeGreaterThan(0);
    expect(blocked.snapshot.tier1_remaining).toBe(8);

    // Allowed again after 60s
    const resumed = tracker.consumeChat('g1', '203.0.113.5', t0 + 60_001);
    expect(resumed.burstLimited).toBe(false);
  });

  it('enforces web search (5/3h + 15/10m global), image upload (5/3h), and image gen (3/3h)', () => {
    const tracker = new QuotaTracker(basePolicy);
    const t0 = 1_700_000_000_000;

    for (let i = 0; i < 5; i++) {
      expect(tracker.consumeWebSearch('g1', '10.0.0.1', t0).allowed).toBe(true);
      expect(tracker.consumeWebSearch('g2', '10.0.0.2', t0).allowed).toBe(true);
      expect(tracker.consumeWebSearch('g3', '10.0.0.3', t0).allowed).toBe(true);
    }
    expect(tracker.consumeWebSearch('g1', '10.0.0.1', t0).allowed).toBe(false);
    const globalHit = tracker.consumeWebSearch('g4', '10.0.0.4', t0);
    expect(globalHit.allowed).toBe(false);
    expect(globalHit.globalLimited).toBe(true);

    // Resets global 10m ceiling after 10 minutes
    expect(tracker.consumeWebSearch('g4', '10.0.0.4', t0 + 600_001).allowed).toBe(true);

    for (let i = 0; i < 5; i++) {
      expect(tracker.consumeImageUpload('g1', '10.0.0.1', t0).allowed).toBe(true);
    }
    expect(tracker.consumeImageUpload('g1', '10.0.0.1', t0).allowed).toBe(false);

    for (let i = 0; i < 3; i++) {
      expect(tracker.consumeImageGen('g1', '10.0.0.1', t0).allowed).toBe(true);
    }
    expect(tracker.consumeImageGen('g1', '10.0.0.1', t0).allowed).toBe(false);
  });

  it('enforces concurrency semaphores with idempotent release', () => {
    const tracker = new QuotaTracker(basePolicy);
    const r1 = tracker.acquireChatSlot();
    const r2 = tracker.acquireChatSlot();
    const r3 = tracker.acquireChatSlot();
    expect(r1).not.toBeNull();
    expect(r2).not.toBeNull();
    expect(r3).not.toBeNull();
    expect(tracker.acquireChatSlot()).toBeNull();

    // Double release must not over-decrement
    r1?.();
    r1?.();
    const r4 = tracker.acquireChatSlot();
    expect(r4).not.toBeNull();
    expect(tracker.acquireChatSlot()).toBeNull();

    const g1 = tracker.acquireImageGenSlot();
    expect(g1).not.toBeNull();
    expect(tracker.acquireImageGenSlot()).toBeNull();
    g1?.();
    expect(tracker.acquireImageGenSlot()).not.toBeNull();
  });

  it('evicts oldest buckets via LRU when exceeding maxBuckets', () => {
    const tracker = new QuotaTracker(basePolicy, 10);
    const t0 = 1_700_000_000_000;
    for (let i = 0; i < 25; i++) {
      tracker.consumeChat(`guest-${i}`, `10.0.0.${i}`, t0);
    }
    const counts = tracker.getBucketCounts();
    expect(counts.guests).toBe(10);
    expect(counts.ips).toBe(10);
  });
});
