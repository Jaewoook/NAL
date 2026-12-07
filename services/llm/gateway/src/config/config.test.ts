import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { loadConfig } from './config.js';

const guestConfigPath = fileURLToPath(new URL('../../../guest-config.yaml', import.meta.url));

function baseEnv(): Record<string, string | undefined> {
  return {
    GUEST_API_KEY: 'test-guest-key',
    WEBUI_SECRET_KEY: 'test-webui-secret-key-at-least-32-chars',
    GUEST_SESSION_SECRET: 'test-session-secret-at-least-32-chars',
    TURNSTILE_SECRET_KEY: 'test-turnstile-secret',
    TURNSTILE_SITE_KEY: 'test-turnstile-site',
  };
}

describe('loadConfig', () => {
  it('loads guest-config.yaml and valid env defaults', () => {
    const config = loadConfig(guestConfigPath, baseEnv());

    expect(config.policy.window_seconds).toBe(10800);
    expect(config.policy.tier1.max_messages).toBe(12);
    expect(config.policy.tier2.max_messages).toBe(18);
    expect(config.policy.image_gen.enabled).toBe(false);
    expect(config.trustedProxyBlockList.check('172.22.0.3', 'ipv4')).toBe(true);
    expect(config.trustedProxyBlockList.check('10.0.0.1', 'ipv4')).toBe(false);
  });

  it('supports subnet CIDRs in TRUSTED_PROXY_CIDRS', () => {
    const config = loadConfig(guestConfigPath, {
      ...baseEnv(),
      TRUSTED_PROXY_CIDRS: '172.22.0.0/24',
    });

    expect(config.trustedProxyBlockList.check('172.22.0.99', 'ipv4')).toBe(true);
    expect(config.trustedProxyBlockList.check('172.22.1.1', 'ipv4')).toBe(false);
  });

  it('refuses TURNSTILE_BYPASS_DEV=true outside development', () => {
    const env = {
      ...baseEnv(),
      TURNSTILE_BYPASS_DEV: 'true',
      APP_ENV: 'production',
    };

    expect(() => loadConfig(guestConfigPath, env)).toThrow(
      'TURNSTILE_BYPASS_DEV=true is only allowed when APP_ENV=development'
    );
  });

  it('allows TURNSTILE_BYPASS_DEV=true in development without Turnstile keys', () => {
    const env = {
      GUEST_API_KEY: 'test-guest-key',
      WEBUI_SECRET_KEY: 'test-webui-secret',
      GUEST_SESSION_SECRET: 'test-session-secret',
      TURNSTILE_BYPASS_DEV: 'true',
      APP_ENV: 'development',
    };

    const config = loadConfig(guestConfigPath, env);

    expect(config.turnstileBypassDev).toBe(true);
    expect(config.turnstileSecretKey).toBe('');
    expect(config.appEnv).toBe('development');
  });

  it('rejects missing required secrets', () => {
    expect(() => loadConfig(guestConfigPath, { ...baseEnv(), WEBUI_SECRET_KEY: '' })).toThrow(
      'WEBUI_SECRET_KEY is required'
    );
    expect(() => loadConfig(guestConfigPath, { ...baseEnv(), GUEST_SESSION_SECRET: '' })).toThrow(
      'GUEST_SESSION_SECRET is required'
    );
    expect(() => loadConfig(guestConfigPath, { ...baseEnv(), GUEST_API_KEY: '' })).toThrow(
      'GUEST_API_KEY is required'
    );
    expect(() => loadConfig(guestConfigPath, { ...baseEnv(), TURNSTILE_SECRET_KEY: '' })).toThrow(
      'TURNSTILE_SECRET_KEY is required'
    );
  });

  it('rejects invalid TRUSTED_PROXY_CIDRS', () => {
    expect(() =>
      loadConfig(guestConfigPath, { ...baseEnv(), TRUSTED_PROXY_CIDRS: 'invalid/32' })
    ).toThrow('Invalid IP address');

    expect(() =>
      loadConfig(guestConfigPath, { ...baseEnv(), TRUSTED_PROXY_CIDRS: '192.168.1.1/33' })
    ).toThrow('Invalid prefix length 33');

    expect(() =>
      loadConfig(guestConfigPath, { ...baseEnv(), TRUSTED_PROXY_CIDRS: '192.168.1.1' })
    ).toThrow('Invalid CIDR format');
  });

  it('enforces 32-character minimum secrets only in production', () => {
    expect(() =>
      loadConfig(guestConfigPath, {
        ...baseEnv(),
        APP_ENV: 'production',
        WEBUI_SECRET_KEY: 'short-webui-secret',
      })
    ).toThrow('WEBUI_SECRET_KEY must be at least 32 characters in production');

    expect(() =>
      loadConfig(guestConfigPath, {
        ...baseEnv(),
        APP_ENV: 'production',
        GUEST_SESSION_SECRET: 'short-session-secret',
      })
    ).toThrow('GUEST_SESSION_SECRET must be at least 32 characters in production');

    const config = loadConfig(guestConfigPath, {
      ...baseEnv(),
      APP_ENV: 'test',
      WEBUI_SECRET_KEY: 'short-webui-secret',
      GUEST_SESSION_SECRET: 'short-session-secret',
    });

    expect(config.webUISecretKey).toBe('short-webui-secret');
    expect(config.guestSessionSecret).toBe('short-session-secret');
  });

  it('rejects invalid OPEN_WEBUI_URL schemes', () => {
    expect(() =>
      loadConfig(guestConfigPath, { ...baseEnv(), OPEN_WEBUI_URL: 'ftp://bad-scheme' })
    ).toThrow();
  });
});
