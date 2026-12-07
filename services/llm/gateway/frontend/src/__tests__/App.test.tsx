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
    image_gen_enabled: false,
    verified: true,
    quota: {
      tier: 'standard',
      window_seconds: 10800,
      tier1_remaining: 12,
      tier1_limit: 12,
      tier2_remaining: 18,
      tier2_limit: 18,
      web_search_remaining: 5,
      web_search_limit: 5,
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
  it('renders Atlas AI branding, Sign in link, circular quota ring percentage, and hides image generation when disabled', async () => {
    vi.spyOn(apiClient, 'get').mockResolvedValueOnce({ data: makeConfig(), status: 200 });

    renderApp();

    const signIn = await screen.findByTestId('sign-in-link');
    expect(signIn.getAttribute('href')).toBe('/oauth/oidc/login');
    expect(screen.getByRole('heading', { name: 'Atlas AI' })).toBeInTheDocument();
    expect(screen.getByPlaceholderText('Message Atlas AI...')).toBeInTheDocument();
    expect(screen.queryByText(/NAL AI/)).not.toBeInTheDocument();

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

  it('shows Tier 2 fast-mode banner with percentage and disables Web Search & Image Upload toggles in fallback tier', async () => {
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
    expect(screen.getByTestId('web-search-toggle')).toBeDisabled();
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
});
