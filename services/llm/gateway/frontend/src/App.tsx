import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import axios from 'axios';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  fetchGuestConfig,
  GuestApiError,
  generateGuestImage,
  streamGuestChat,
  verifyTurnstileSession,
} from './api/client';
import { Composer } from './components/Composer';
import { MessageList } from './components/MessageList';
import { TopBar } from './components/TopBar';
import { TurnstileGate } from './components/TurnstileGate';
import type { ChatMessage, GuestConfigResponse } from './types';
import { type PreparedImage, prepareImageForUpload } from './utils/imageResize';

export const GUEST_CONFIG_QUERY_KEY = ['guest-config'] as const;

export function App() {
  const queryClient = useQueryClient();

  const {
    data: config,
    isPending: isConfigPending,
    isError: isConfigError,
    refetch: refetchConfig,
  } = useQuery({
    queryKey: GUEST_CONFIG_QUERY_KEY,
    queryFn: fetchGuestConfig,
  });

  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);
  const [turnstileError, setTurnstileError] = useState<string | null>(null);

  const [selectedModelId, setSelectedModelId] = useState('');
  const [input, setInput] = useState('');
  const [webSearchActive, setWebSearchActive] = useState(false);
  const [imageGenMode, setImageGenMode] = useState(false);
  const [attachedImage, setAttachedImage] = useState<PreparedImage | null>(null);
  const [isStreaming, setIsStreaming] = useState(false);

  const controllerRef = useRef<AbortController | null>(null);
  const attachSeqRef = useRef(0);

  const updateConfig = useCallback(
    (updater: (current: GuestConfigResponse) => GuestConfigResponse) => {
      queryClient.setQueryData<GuestConfigResponse>(GUEST_CONFIG_QUERY_KEY, (current) =>
        current ? updater(current) : current
      );
    },
    [queryClient]
  );

  useEffect(() => {
    if (!config) {
      return;
    }
    setSelectedModelId((prev) =>
      prev && config.models.some((m) => m.id === prev) ? prev : (config.models[0]?.id ?? '')
    );
    if (config.quota.tier !== 'standard' || config.quota.web_search_remaining <= 0) {
      setWebSearchActive(false);
    }
    if (
      !config.image_gen_enabled ||
      config.quota.tier !== 'standard' ||
      config.quota.image_gen_remaining <= 0
    ) {
      setImageGenMode(false);
    }
  }, [config]);

  const { mutate: verifySession } = useMutation({
    mutationFn: verifyTurnstileSession,
    onSuccess: (result) => {
      updateConfig((current) => ({
        ...current,
        verified: result.verified,
        quota: result.quota,
      }));
      setTurnstileError(null);
    },
    onError: (err) => {
      setTurnstileError(
        err instanceof GuestApiError ? err.message : 'Verification failed. Please try again.'
      );
    },
  });

  const handleVerified = useCallback(
    (token: string): void => {
      setTurnstileError(null);
      verifySession(token);
    },
    [verifySession]
  );

  const { mutate: generateImage, isPending: isGeneratingImage } = useMutation({
    mutationFn: generateGuestImage,
    onSuccess: (res) => {
      updateConfig((current) => ({ ...current, quota: res.quota }));
      setMessages((current) => [
        ...current,
        {
          id: crypto.randomUUID(),
          role: 'assistant',
          content: '',
          generatedImageUrl: res.data_uri,
        },
      ]);
    },
    onError: (err) => {
      if (err instanceof GuestApiError) {
        if (err.code === 'turnstile_required') {
          updateConfig((current) => ({ ...current, verified: false }));
        }
        if (err.quota) {
          const nextQuota = err.quota;
          updateConfig((current) => ({ ...current, quota: nextQuota }));
        }
      }
      setStatusNotice(
        err instanceof GuestApiError ? err.message : 'Image generation failed. Please try again.'
      );
    },
  });

  const isBusy = isStreaming || isGeneratingImage;

  const handleAttachImage = useCallback(
    (file: File): void => {
      const seq = attachSeqRef.current + 1;
      attachSeqRef.current = seq;
      void prepareImageForUpload(file, {
        maxDimension: config?.image_upload_max_dimension,
        maxOutputBytes: config?.image_upload_max_bytes,
      })
        .then((prepared) => {
          if (attachSeqRef.current !== seq) {
            return;
          }
          setAttachedImage(prepared);
          setStatusNotice(null);
        })
        .catch((err) => {
          if (attachSeqRef.current !== seq) {
            return;
          }
          setStatusNotice(
            err instanceof Error ? err.message : 'Could not read that image. Please try again.'
          );
        });
    },
    [config?.image_upload_max_bytes, config?.image_upload_max_dimension]
  );

  const handleStop = useCallback(() => {
    controllerRef.current?.abort();
  }, []);

  const handleNewChat = useCallback(() => {
    attachSeqRef.current += 1;
    controllerRef.current?.abort();
    controllerRef.current = null;
    setMessages([]);
    setAttachedImage(null);
    setStatusNotice(null);
    setIsStreaming(false);
  }, []);

  const handleSend = useCallback(async () => {
    const prompt = input.trim();
    if (
      prompt.length === 0 ||
      !config ||
      !config.verified ||
      config.quota.tier === 'exhausted' ||
      isBusy
    ) {
      return;
    }

    const attachment = attachedImage;

    const canUseImageGen =
      imageGenMode &&
      config.image_gen_enabled &&
      config.quota.tier === 'standard' &&
      config.quota.image_gen_remaining > 0;

    if (canUseImageGen) {
      setMessages((current) => [
        ...current,
        { id: crypto.randomUUID(), role: 'user', content: prompt },
      ]);
      setInput('');
      setAttachedImage(null);
      setStatusNotice(null);
      generateImage(prompt);
      return;
    }

    const userMessage: ChatMessage = {
      id: crypto.randomUUID(),
      role: 'user',
      content: prompt,
      imagePreviewUrl: attachment?.previewUrl,
    };
    const assistantId = crypto.randomUUID();
    const assistantPlaceholder: ChatMessage = {
      id: assistantId,
      role: 'assistant',
      content: '',
      thinking: '',
    };

    const historyForApi = [...messages, userMessage].map((m) => ({
      role: m.role,
      content: m.content,
    }));

    setMessages((current) => [...current, userMessage, assistantPlaceholder]);
    setInput('');
    setAttachedImage(null);
    setStatusNotice(null);
    setIsStreaming(true);

    const controller = new AbortController();
    controllerRef.current = controller;

    const appendDelta = (field: 'content' | 'thinking', delta: string) => {
      setMessages((current) =>
        current.map((m) => (m.id === assistantId ? { ...m, [field]: (m[field] ?? '') + delta } : m))
      );
    };

    try {
      const allowWebSearch =
        webSearchActive &&
        config.web_search_enabled &&
        config.quota.tier === 'standard' &&
        config.quota.web_search_remaining > 0;

      await streamGuestChat(
        {
          model: selectedModelId,
          messages: historyForApi,
          webSearch: allowWebSearch,
          imageBase64: attachment?.base64,
          signal: controller.signal,
        },
        {
          onMeta: (meta) => {
            updateConfig((current) => ({ ...current, quota: meta.quota }));
            setMessages((current) =>
              current.map((m) =>
                m.id === assistantId
                  ? {
                      ...m,
                      modelUsed: meta.effective_model,
                      isFallback: meta.tier === 'fallback',
                    }
                  : m
              )
            );
            if (meta.web_search_limit_reached) {
              setStatusNotice('Web search guest limit reached for this 3-hour window.');
            }
          },
          onSources: (sources) => {
            setMessages((current) =>
              current.map((m) => (m.id === assistantId ? { ...m, sources } : m))
            );
          },
          onThinking: (delta) => appendDelta('thinking', delta),
          onContent: (delta) => appendDelta('content', delta),
          onError: (err) => setStatusNotice(err.message),
        }
      );
    } catch (err) {
      // Remove empty assistant placeholder if request failed before any tokens streamed
      setMessages((current) =>
        current.filter(
          (m) =>
            !(
              m.id === assistantId &&
              m.content.length === 0 &&
              (m.thinking ?? '').length === 0
            )
        )
      );
      if (err instanceof GuestApiError) {
        if (err.code === 'turnstile_required') {
          updateConfig((current) => ({ ...current, verified: false }));
        }
        if (err.quota) {
          const nextQuota = err.quota;
          updateConfig((current) => ({ ...current, quota: nextQuota }));
        }
        if (err.code === 'burst_limited') {
          setStatusNotice('You are sending messages too quickly. Wait a few seconds and retry.');
        } else if (err.code === 'server_busy') {
          setStatusNotice(
            'Atlas is busy right now. Try again shortly or sign in with your NAL account.'
          );
        } else {
          setStatusNotice(err.message);
        }
      } else if (axios.isCancel(err) || (err instanceof Error && err.name === 'AbortError')) {
        setStatusNotice(null);
      } else {
        setStatusNotice('Something went wrong while streaming. Please try again.');
      }
    } finally {
      controllerRef.current = null;
      setIsStreaming(false);
    }
  }, [
    attachedImage,
    config,
    generateImage,
    imageGenMode,
    input,
    isBusy,
    messages,
    selectedModelId,
    updateConfig,
    webSearchActive,
  ]);

  if (isConfigPending) {
    return (
      <div className="flex h-dvh items-center justify-center bg-zinc-50 text-zinc-700 dark:bg-zinc-950 dark:text-zinc-200">
        <div className="flex items-center gap-3 text-sm">
          <span className="h-2 w-2 animate-pulse rounded-full bg-violet-500" />
          <span>Loading guest session...</span>
        </div>
      </div>
    );
  }

  if (isConfigError || !config) {
    return (
      <div className="flex h-dvh flex-col items-center justify-center gap-4 bg-zinc-50 text-center text-zinc-700 dark:bg-zinc-950 dark:text-zinc-200">
        <p className="max-w-sm px-6 text-sm text-zinc-500 dark:text-zinc-400">
          Could not load guest configuration. Please try again.
        </p>
        <button
          type="button"
          onClick={() => void refetchConfig()}
          className="rounded-lg border border-zinc-300 bg-white px-4 py-2 text-sm text-zinc-800 hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
        >
          Retry
        </button>
      </div>
    );
  }

  const selectedModel = config.models.find((m) => m.id === selectedModelId) ?? config.models[0];

  return (
    <div className="flex h-dvh flex-col bg-zinc-50 text-zinc-900 dark:bg-zinc-950 dark:text-zinc-100">
      <TopBar
        models={config.models}
        selectedModelId={selectedModelId}
        onSelectModel={setSelectedModelId}
        fallbackModel={config.fallback_model}
        quota={config.quota}
        onNewChat={handleNewChat}
      />
      <main className="flex-1 overflow-y-auto">
        {!config.verified && (
          <TurnstileGate
            siteKey={config.turnstile_site_key}
            bypassDev={config.turnstile_bypass_dev}
            onVerified={handleVerified}
            errorMessage={turnstileError}
          />
        )}
        <MessageList messages={messages} isStreaming={isBusy} />
      </main>
      <Composer
        input={input}
        onInputChange={setInput}
        onSend={() => void handleSend()}
        onStop={handleStop}
        isStreaming={isBusy}
        verified={config.verified}
        quota={config.quota}
        selectedModel={selectedModel}
        fallbackModel={config.fallback_model}
        webSearchEnabled={config.web_search_enabled}
        webSearchActive={webSearchActive}
        onToggleWebSearch={() => setWebSearchActive((v) => !v)}
        imageUploadEnabled={config.image_upload_enabled}
        attachedImagePreview={attachedImage?.previewUrl ?? null}
        onAttachImage={handleAttachImage}
        onRemoveImage={() => setAttachedImage(null)}
        imageGenEnabled={config.image_gen_enabled}
        imageGenMode={imageGenMode}
        onToggleImageGenMode={() => setImageGenMode((v) => !v)}
        statusNotice={statusNotice}
      />
    </div>
  );
}
