import type { SearchSource } from '../../src/shared/contracts';

export type {
  ChatMetaEvent,
  FallbackModelConfig as FallbackModel,
  GuestConfigResponse,
  ModelConfig as GuestModel,
  QuotaSnapshot,
  QuotaTier,
  SearchSource,
} from '../../src/shared/contracts';

export interface ChatMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  thinking?: string;
  sources?: SearchSource[];
  searchingQuery?: string | null;
  imagePreviewUrl?: string;
  generatedImageUrl?: string;
  modelUsed?: string;
  isFallback?: boolean;
}
