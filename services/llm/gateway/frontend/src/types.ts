export type QuotaTier = 'standard' | 'fallback' | 'exhausted';

export interface GuestModel {
  id: string;
  display_name: string;
  supports_vision: boolean;
}

export interface FallbackModel {
  id: string;
  disable_thinking: boolean;
}

export interface QuotaSnapshot {
  tier: QuotaTier;
  window_seconds: number;
  tier1_remaining: number;
  tier1_limit: number;
  tier2_remaining: number;
  tier2_limit: number;
  web_search_remaining: number;
  web_search_limit: number;
  image_upload_remaining: number;
  image_upload_limit: number;
  image_gen_remaining: number;
  image_gen_limit: number;
  reset_at: string | null;
}

export interface GuestConfigResponse {
  turnstile_site_key: string;
  turnstile_bypass_dev: boolean;
  models: GuestModel[];
  fallback_model: FallbackModel;
  web_search_enabled: boolean;
  image_upload_enabled: boolean;
  image_upload_max_bytes?: number;
  image_upload_max_dimension?: number;
  image_gen_enabled: boolean;
  verified: boolean;
  quota: QuotaSnapshot;
}

export interface SearchSource {
  title: string;
  url: string;
  snippet: string;
}

export interface ChatMetaEvent {
  tier: QuotaTier;
  effective_model: string;
  thinking_enabled: boolean;
  web_search_used: boolean;
  web_search_limit_reached: boolean;
  quota: QuotaSnapshot;
}

export interface ChatMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  thinking?: string;
  sources?: SearchSource[];
  imagePreviewUrl?: string;
  generatedImageUrl?: string;
  modelUsed?: string;
  isFallback?: boolean;
}
