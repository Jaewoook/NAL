import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { forwardRef, useImperativeHandle } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { apiClient } from '../api/client';
import type { GuestConfigResponse } from '../types';

const mockTurnstileReset = vi.fn();

vi.mock('@marsidev/react-turnstile', () => ({
  Turnstile: forwardRef(function MockTurnstile(
    {
      siteKey,
      onSuccess,
    }: {
      siteKey: string;
      onSuccess?: (token: string) => void;
    },
    ref
  ) {
    useImperativeHandle(ref, () => ({
      reset: mockTurnstileReset,
    }));
    return (
      <button
        type="button"
        data-testid="mock-turnstile-widget"
        data-sitekey={siteKey}
        onClick={() => onSuccess?.('mock-turnstile-token')}
      >
        Solve Turnstile
      </button>
    );
  }),
}));

function renderApp() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <App />
    </QueryClientProvider>
  );
}

function makeConfig(overrides?: Partial<GuestConfigResponse>): GuestConfigResponse {
  return {
    turnstile_site_key: 'test-site-key',
    turnstile_bypass_dev: true,
    models: [
      {
        id: 'Qwen 3.8 Flash Next (4Bit)',
        display_name: 'Qwen 3.8 Flash Next',
        supports_vision: true,
      },
    ],
    fallback_model: { id: 'Qwen 4 35B A3B (4Bit)', disable_thinking: true },
    web_search_enabled: true,
    image_upload_enabled: true,
    image_upload_max_bytes: 5 * 1024 * 1024,
    image_upload_max_dimension: 1024,
    image_gen_enabled: false,
    verified: true,
    quota: {
      tier: 'standard',
      window_seconds: 10800,
      tier1_remaining: 12,
      tier1_limit: 12,
      tier2_remaining: 18,
      tier2_limit: 18,
      image_upload_remaining: 5,
      image_upload_limit: 5,
      image_gen_remaining: 3,
      image_gen_limit: 3,
      reset_at: null,
    },
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  mockTurnstileReset.mockClear();
});

describe('Guest UI App', () => {
  it('renders Atlas AI logo link to nal.jaewook.dev, quiet footer Sign in, circular quota ring, and hides Guest badge', async () => {
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: makeConfig(), status: 200 });

    renderApp();

    const brandLink = await screen.findByTestId('brand-link');
    expect(brandLink.getAttribute('href')).toBe('https://nal.jaewook.dev');
    expect(brandLink).toHaveTextContent('Atlas AI');

    const signIn = screen.getByTestId('sign-in-link');
    expect(signIn.getAttribute('href')).toBe('/oauth/oidc/login');
    expect(signIn.closest('footer')).not.toBeNull();
    expect(signIn.closest('header')).toBeNull();

    expect(screen.getByRole('heading', { name: 'Atlas AI' })).toBeInTheDocument();
    expect(screen.getByPlaceholderText('Message Atlas AI...')).toBeInTheDocument();
    expect(screen.queryByText(/^Guest$/)).not.toBeInTheDocument();
    expect(screen.queryByText(/NAL AI/)).not.toBeInTheDocument();
    expect(screen.queryByText(/local/i)).not.toBeInTheDocument();
    expect(screen.getAllByText(/Built on/i).length).toBeGreaterThanOrEqual(2);

    const quotaPill = screen.getByTestId('quota-pill');
    expect(quotaPill.closest('footer')).not.toBeNull();
    expect(quotaPill.closest('header')).toBeNull();
    expect(quotaPill).toHaveTextContent('100%');
    expect(quotaPill).not.toHaveTextContent('12/12');
    expect(quotaPill.querySelector('[data-testid="quota-ring"]')).toHaveAttribute(
      'data-percent',
      '100'
    );

    fireEvent.click(quotaPill);
    const popover = screen.getByTestId('quota-popover');
    expect(popover).toHaveTextContent('100%');
    expect(popover).not.toHaveTextContent('12 / 12');

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByTestId('quota-popover')).not.toBeInTheDocument();

    expect(screen.queryByTestId('web-search-toggle')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Attach image' })).toBeInTheDocument();
    expect(screen.queryByTestId('image-gen-toggle')).not.toBeInTheDocument();
    expect(screen.queryByTestId('low-quota-notice')).not.toBeInTheDocument();
  });

  it('shows low-quota percentage notice when priority quota <= 25% and displays image-gen when enabled', async () => {
    const cfg = makeConfig({
      image_gen_enabled: true,
      quota: {
        ...makeConfig().quota,
        tier1_remaining: 2,
      },
    });
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    renderApp();

    expect(await screen.findByTestId('low-quota-notice')).toHaveTextContent(
      '17% priority quota left'
    );
    expect(screen.getByTestId('quota-pill')).toHaveTextContent('17%');
    expect(screen.getByTestId('image-gen-toggle')).toBeInTheDocument();
  });

  it('shows Tier 2 fast-mode banner with percentage and disables Image Upload in fallback tier', async () => {
    const cfg = makeConfig({
      quota: {
        ...makeConfig().quota,
        tier: 'fallback',
        tier1_remaining: 0,
        tier2_remaining: 14,
      },
    });
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    renderApp();

    const banner = await screen.findByTestId('fallback-banner');
    expect(banner).toHaveTextContent('Qwen 4 35B A3B (4Bit)');
    expect(banner).toHaveTextContent('78% fast quota left');
    expect(screen.getByTestId('quota-pill')).toHaveTextContent('78% fast');
    expect(screen.queryByTestId('web-search-toggle')).not.toBeInTheDocument();
    expect(screen.getByTestId('image-upload-button')).toBeDisabled();
  });

  it('shows Tier 3 exhausted Sign-In wall, 0% ring, and disables composer when quota is exhausted', async () => {
    const cfg = makeConfig({
      quota: {
        ...makeConfig().quota,
        tier: 'exhausted',
        tier1_remaining: 0,
        tier2_remaining: 0,
        reset_at: '2026-12-07T21:00:00.000Z',
      },
    });
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    renderApp();

    expect(await screen.findByTestId('exhausted-banner')).toBeInTheDocument();
    expect(screen.getByTestId('quota-pill')).toHaveTextContent('0%');
    expect(
      screen.getByTestId('quota-pill').querySelector('[data-testid="quota-ring"]')
    ).toHaveAttribute('data-percent', '0');
    expect(screen.getByRole('textbox')).toBeDisabled();
  });

  it('mounts Turnstile widget when unverified and unlocks composer after session mutation succeeds', async () => {
    const cfg = makeConfig({
      verified: false,
      turnstile_bypass_dev: false,
    });
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });
    const postSpy = vi.spyOn(apiClient, 'post').mockResolvedValueOnce({
      data: { verified: true, quota: cfg.quota },
      status: 200,
    });

    renderApp();

    const widget = await screen.findByTestId('mock-turnstile-widget');
    expect(widget.getAttribute('data-sitekey')).toBe('test-site-key');
    expect(screen.getByRole('textbox')).toBeDisabled();

    fireEvent.click(widget);

    await waitFor(() => {
      expect(screen.queryByTestId('turnstile-gate')).not.toBeInTheDocument();
    });
    expect(postSpy).toHaveBeenCalledWith('/session', {
      turnstile_token: 'mock-turnstile-token',
    });
    expect(screen.getByRole('textbox')).not.toBeDisabled();
  });

  it('shows Retry UI when initial config query fails and recovers on refetch', async () => {
    const getSpy = vi
      .spyOn(apiClient, 'get')
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce({ data: makeConfig(), status: 200 });

    renderApp();

    const retryBtn = await screen.findByRole('button', { name: 'Retry' });
    fireEvent.click(retryBtn);

    expect(await screen.findByTestId('quota-pill')).toHaveTextContent('100%');
    expect(getSpy).toHaveBeenCalledTimes(2);
  });

  it('restores the typed prompt and removes the orphaned user bubble when /chat rejects pre-stream', async () => {
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: makeConfig(), status: 200 });
    vi.spyOn(apiClient, 'post').mockRejectedValueOnce({
      isAxiosError: true,
      message: '503',
      response: {
        status: 503,
        data: { code: 'server_busy', message: 'Atlas is busy right now.' },
      },
    });

    renderApp();

    const textbox = await screen.findByRole('textbox');
    fireEvent.change(textbox, { target: { value: 'my important prompt' } });

    const sendButton = screen.getByRole('button', { name: /send/i });
    fireEvent.click(sendButton);

    await waitFor(() => {
      expect(textbox).toHaveValue('my important prompt');
    });
    expect(screen.queryByText('my important prompt', { selector: 'p' })).not.toBeInTheDocument();
  });

  it('restores the typed prompt and removes empty bubbles when SSE emits an error before any token', async () => {
    const cfg = makeConfig();
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    const encoder = new TextEncoder();
    const sseStream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(
          encoder.encode(
            `event: meta\ndata: ${JSON.stringify({
              tier: 'standard',
              effective_model: 'qwen-flash',
              quota: cfg.quota,
            })}\n\n`
          )
        );
        controller.enqueue(
          encoder.encode(
            `event: error\ndata: ${JSON.stringify({
              code: 'upstream_error',
              message: 'Model inference failed.',
            })}\n\n`
          )
        );
        controller.enqueue(encoder.encode('event: done\ndata: {}\n\n'));
        controller.close();
      },
    });
    vi.spyOn(apiClient, 'post').mockResolvedValueOnce({ data: sseStream, status: 200 });

    renderApp();

    const textbox = await screen.findByRole('textbox');
    fireEvent.change(textbox, { target: { value: 'retry this prompt' } });

    const sendButton = screen.getByRole('button', { name: /send/i });
    fireEvent.click(sendButton);

    expect(await screen.findByText('Model inference failed.')).toBeInTheDocument();
    await waitFor(() => {
      expect(textbox).toHaveValue('retry this prompt');
    });
    expect(screen.queryByText('retry this prompt', { selector: 'p' })).not.toBeInTheDocument();
  });

  it('shows Searching the web indicator on status event, renders sources, and omits Web search quota row', async () => {
    const cfg = makeConfig();
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    const encoder = new TextEncoder();
    let emitNext!: (chunk: string) => void;
    let finishStream!: () => void;
    const sseStream = new ReadableStream<Uint8Array>({
      start(controller) {
        emitNext = (chunk: string) => controller.enqueue(encoder.encode(chunk));
        finishStream = () => controller.close();
      },
    });
    vi.spyOn(apiClient, 'post').mockResolvedValueOnce({ data: sseStream, status: 200 });

    renderApp();

    const quotaPill = await screen.findByTestId('quota-pill');
    fireEvent.click(quotaPill);
    expect(screen.getByTestId('quota-popover')).not.toHaveTextContent('Web search');
    fireEvent.keyDown(window, { key: 'Escape' });

    const textbox = screen.getByRole('textbox');
    fireEvent.change(textbox, { target: { value: 'Latest NAL news' } });
    fireEvent.click(screen.getByRole('button', { name: /send/i }));

    emitNext('event: status\ndata: {"phase":"searching","query":"NAL news"}\n\n');
    const indicator = await screen.findByTestId('searching-indicator');
    expect(indicator).toHaveAttribute('role', 'status');
    expect(indicator).toHaveTextContent('Searching the web...');

    emitNext(
      'event: sources\ndata: [{"title":"NAL Docs","url":"https://nal.jaewook.dev/","snippet":"Info"}]\n\n'
    );
    emitNext('event: status\ndata: {"phase":"answering"}\n\n');
    emitNext('event: content\ndata: {"delta":"Grounded answer"}\n\n');
    emitNext('event: done\ndata: {}\n\n');
    finishStream();

    expect(await screen.findByText('Grounded answer')).toBeInTheDocument();
    expect(screen.queryByTestId('searching-indicator')).not.toBeInTheDocument();
    expect(screen.getByText('NAL Docs')).toBeInTheDocument();
  });

  it('rolls back optimistic prompt when Pass 2 fails after Pass 1 thinking tokens', async () => {
    const cfg = makeConfig();
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: cfg, status: 200 });

    const encoder = new TextEncoder();
    const sseStream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(encoder.encode('event: thinking\ndata: {"delta":"let me check"}\n\n'));
        controller.enqueue(
          encoder.encode(
            'event: error\ndata: {"code":"upstream_error","message":"Pass 2 failed."}\n\n'
          )
        );
        controller.close();
      },
    });
    vi.spyOn(apiClient, 'post').mockResolvedValueOnce({ data: sseStream, status: 200 });

    renderApp();

    const textbox = await screen.findByRole('textbox');
    fireEvent.change(textbox, { target: { value: 'prompt before pass2 error' } });
    fireEvent.click(screen.getByRole('button', { name: /send/i }));

    expect(await screen.findByText('Pass 2 failed.')).toBeInTheDocument();
    await waitFor(() => {
      expect(textbox).toHaveValue('prompt before pass2 error');
    });
    expect(screen.queryByText('let me check')).not.toBeInTheDocument();
  });
});
