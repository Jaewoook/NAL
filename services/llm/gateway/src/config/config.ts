import { readFileSync } from 'node:fs';
import net from 'node:net';
import { parse } from 'yaml';
import { z } from 'zod';

const ModelConfigSchema = z.object({
  id: z.string().trim().min(1),
  display_name: z.string().trim().min(1),
  supports_vision: z.boolean(),
});

const FallbackModelConfigSchema = z.object({
  id: z.string().trim().min(1),
  disable_thinking: z.boolean(),
});

const Tier1ConfigSchema = z.object({
  max_messages: z.number().int().positive(),
  max_tokens: z.number().int().positive(),
  max_context_messages: z.number().int().positive(),
  max_context_chars: z.number().int().positive(),
});

const Tier2ConfigSchema = z.object({
  max_messages: z.number().int().min(0),
  max_tokens: z.number().int().positive(),
  max_context_messages: z.number().int().positive(),
  max_context_chars: z.number().int().positive(),
});

const WebSearchConfigSchema = z.object({
  enabled: z.boolean(),
  max_per_window: z.number().int().min(0),
  global_max_per_10m: z.number().int().positive(),
  max_results: z.number().int().positive(),
  searxng_url: z.url({ protocol: /^https?$/ }),
});

const ImageUploadConfigSchema = z
  .object({
    enabled: z.boolean(),
    max_per_window: z.number().int().min(0),
    max_bytes: z.number().int().positive(),
    max_dimension: z.number().int().positive(),
    max_source_dimension: z.number().int().positive().optional(),
    max_source_pixels: z.number().int().positive().optional(),
  })
  .refine((val) => val.max_source_dimension !== undefined || val.max_source_pixels !== undefined, {
    message: 'image_upload requires at least one of max_source_dimension or max_source_pixels',
  })
  .transform((val) => {
    const dim = val.max_source_dimension ?? val.max_source_pixels ?? 8192;
    return { ...val, max_source_dimension: dim, max_source_pixels: dim };
  });

const ImageGenConfigSchema = z.object({
  enabled: z.boolean(),
  model: z.string(),
  max_per_window: z.number().int().min(0),
  global_max_concurrent: z.number().int().positive(),
  max_prompt_chars: z.number().int().positive(),
});

const GuestPolicySchema = z.object({
  window_seconds: z.number().int().positive(),
  ip_quota_multiplier: z.number().int().min(1),
  burst_rpm: z.number().int().positive(),
  global_max_concurrent_chats: z.number().int().positive(),
  main_models: z.array(ModelConfigSchema).min(1),
  fallback_model: FallbackModelConfigSchema,
  tier1: Tier1ConfigSchema,
  tier2: Tier2ConfigSchema,
  web_search: WebSearchConfigSchema,
  image_upload: ImageUploadConfigSchema,
  image_gen: ImageGenConfigSchema,
});

export type ModelConfig = z.infer<typeof ModelConfigSchema>;
export type FallbackModelConfig = z.infer<typeof FallbackModelConfigSchema>;
export type TierConfig = z.infer<typeof Tier1ConfigSchema>;
export type WebSearchConfig = z.infer<typeof WebSearchConfigSchema>;
export type ImageUploadConfig = z.infer<typeof ImageUploadConfigSchema>;
export type ImageGenConfig = z.infer<typeof ImageGenConfigSchema>;
export type GuestPolicy = z.infer<typeof GuestPolicySchema>;

export interface RuntimeConfig {
  listenHost: string;
  listenPort: number;
  openWebUIUrl: string;
  aiGatewayUrl: string;
  guestApiKey: string;
  webUISecretKey: string;
  guestSessionSecret: string;
  turnstileSiteKey: string;
  turnstileSecretKey: string;
  appEnv: string;
  turnstileBypassDev: boolean;
  guestSessionTtlMinutes: number;
  trustedProxyBlockList: net.BlockList;
  staticDir: string;
  policy: GuestPolicy;
}

const optionalNonEmpty = (fallback: string) =>
  z
    .string()
    .optional()
    .transform((v) => (v === undefined || v === '' ? fallback : v));

const EnvSchema = z
  .object({
    LISTEN_HOST: optionalNonEmpty('0.0.0.0'),
    LISTEN_PORT: optionalNonEmpty('8080')
      .transform((v) => Number(v))
      .pipe(z.number().int().min(1).max(65535)),
    OPEN_WEBUI_URL: optionalNonEmpty('http://open-webui:8080')
      .pipe(z.url({ protocol: /^https?$/ }))
      .transform((v) => v.replace(/\/+$/, '')),
    AIGATEWAY_URL: optionalNonEmpty('http://aigateway:4000')
      .pipe(z.url({ protocol: /^https?$/ }))
      .transform((v) => v.replace(/\/+$/, '')),
    STATIC_DIR: optionalNonEmpty('./dist/public'),
    APP_ENV: optionalNonEmpty('production'),
    TURNSTILE_BYPASS_DEV: optionalNonEmpty('false').transform((v) => v.toLowerCase() === 'true'),
    GUEST_SESSION_TTL_MINUTES: optionalNonEmpty('60')
      .transform((v) => Number(v))
      .pipe(z.number().int().positive()),
    TRUSTED_PROXY_CIDRS: optionalNonEmpty('172.22.0.3/32'),
    WEBUI_SECRET_KEY: z.string().trim().min(1, 'WEBUI_SECRET_KEY is required'),
    GUEST_SESSION_SECRET: z.string().trim().min(1, 'GUEST_SESSION_SECRET is required'),
    GUEST_API_KEY: z.string().trim().min(1, 'GUEST_API_KEY is required'),
    TURNSTILE_SECRET_KEY: z.string().optional().default(''),
    TURNSTILE_SITE_KEY: z.string().optional().default(''),
  })
  .superRefine((data, ctx) => {
    if (data.TURNSTILE_BYPASS_DEV && data.APP_ENV !== 'development') {
      ctx.addIssue({
        code: 'custom',
        message: 'TURNSTILE_BYPASS_DEV=true is only allowed when APP_ENV=development',
      });
    }
    if (!data.TURNSTILE_BYPASS_DEV) {
      if (data.TURNSTILE_SECRET_KEY.trim().length === 0) {
        ctx.addIssue({
          code: 'custom',
          path: ['TURNSTILE_SECRET_KEY'],
          message: 'TURNSTILE_SECRET_KEY is required',
        });
      }
      if (data.TURNSTILE_SITE_KEY.trim().length === 0) {
        ctx.addIssue({
          code: 'custom',
          path: ['TURNSTILE_SITE_KEY'],
          message: 'TURNSTILE_SITE_KEY is required',
        });
      }
    }
    if (data.APP_ENV === 'production') {
      if (data.WEBUI_SECRET_KEY.trim().length < 32) {
        ctx.addIssue({
          code: 'custom',
          path: ['WEBUI_SECRET_KEY'],
          message: 'WEBUI_SECRET_KEY must be at least 32 characters in production',
        });
      }
      if (data.GUEST_SESSION_SECRET.trim().length < 32) {
        ctx.addIssue({
          code: 'custom',
          path: ['GUEST_SESSION_SECRET'],
          message: 'GUEST_SESSION_SECRET must be at least 32 characters in production',
        });
      }
    }
  });

export function parseTrustedProxyBlockList(cidrs: string): net.BlockList {
  const blockList = new net.BlockList();
  const parts = cidrs
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);

  if (parts.length === 0) {
    throw new Error('TRUSTED_PROXY_CIDRS must contain at least one CIDR');
  }

  for (const cidr of parts) {
    const slashIndex = cidr.lastIndexOf('/');
    if (slashIndex === -1) {
      throw new Error(`Invalid CIDR format: ${cidr}`);
    }

    const ipPart = cidr.slice(0, slashIndex);
    const prefixStr = cidr.slice(slashIndex + 1);
    const prefix = Number(prefixStr);

    if (prefixStr === '' || !Number.isInteger(prefix)) {
      throw new Error(`Invalid prefix length in CIDR: ${cidr}`);
    }

    const ipVersion = net.isIP(ipPart);
    if (ipVersion === 0) {
      throw new Error(`Invalid IP address in CIDR: ${ipPart}`);
    }

    const family = ipVersion === 6 ? 'ipv6' : 'ipv4';
    const maxPrefix = ipVersion === 6 ? 128 : 32;

    if (prefix < 0 || prefix > maxPrefix) {
      throw new Error(`Invalid prefix length ${prefix} for ${family} address: ${cidr}`);
    }

    blockList.addSubnet(ipPart, prefix, family);
  }

  return blockList;
}

export function loadConfig(
  configPath: string,
  env: Record<string, string | undefined> = process.env
): RuntimeConfig {
  const yamlContent = readFileSync(configPath, 'utf-8');
  const policy = GuestPolicySchema.parse(parse(yamlContent));
  const parsedEnv = EnvSchema.parse(env);
  const trustedProxyBlockList = parseTrustedProxyBlockList(parsedEnv.TRUSTED_PROXY_CIDRS);

  return {
    listenHost: parsedEnv.LISTEN_HOST,
    listenPort: parsedEnv.LISTEN_PORT,
    openWebUIUrl: parsedEnv.OPEN_WEBUI_URL,
    aiGatewayUrl: parsedEnv.AIGATEWAY_URL,
    guestApiKey: parsedEnv.GUEST_API_KEY,
    webUISecretKey: parsedEnv.WEBUI_SECRET_KEY,
    guestSessionSecret: parsedEnv.GUEST_SESSION_SECRET,
    turnstileSiteKey: parsedEnv.TURNSTILE_SITE_KEY,
    turnstileSecretKey: parsedEnv.TURNSTILE_SECRET_KEY,
    appEnv: parsedEnv.APP_ENV,
    turnstileBypassDev: parsedEnv.TURNSTILE_BYPASS_DEV,
    guestSessionTtlMinutes: parsedEnv.GUEST_SESSION_TTL_MINUTES,
    trustedProxyBlockList,
    staticDir: parsedEnv.STATIC_DIR,
    policy,
  };
}
