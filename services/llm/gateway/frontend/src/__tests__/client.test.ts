import { describe, expect, it, vi } from 'vitest';
import {
  apiClient,
  fetchGuestConfig,
  type GuestApiError,
  generateGuestImage,
  streamGuestChat,
  verifyTurnstileSession,
} from '../api/client';

describe('Guest Axios API client', () => {
  it('fetches config, verifies Turnstile session, and generates images via apiClient', async () => {
    const getSpy = vi.spyOn(apiClient, 'get').mockResolvedValueOnce({
      data: { verified: false, models: [] },
      status: 200,
    });
    const postSpy = vi
      .spyOn(apiClient, 'post')
      .mockResolvedValueOnce({ data: { verified: true, quota: {} }, status: 200 })
      .mockResolvedValueOnce({
        data: { data_uri: 'data:image/png;base64,abc', quota: {} },
        status: 200,
      });

    const cfg = await fetchGuestConfig();
    expect(cfg.verified).toBe(false);
    expect(getSpy).toHaveBeenCalledWith('/config');

    const sess = await verifyTurnstileSession('tok-123');
    expect(sess.verified).toBe(true);
    expect(postSpy).toHaveBeenNthCalledWith(1, '/session', { turnstile_token: 'tok-123' });

    const img = await generateGuestImage('a sunset');
    expect(img.data_uri).toBe('data:image/png;base64,abc');
    expect(postSpy).toHaveBeenNthCalledWith(2, '/images/generations', { prompt: 'a sunset' });

    getSpy.mockRestore();
    postSpy.mockRestore();
  });

  it('streams SSE events (including CRLF frames) through Axios responseType stream', async () => {
    const encoder = new TextEncoder();
    const sseStream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(
          encoder.encode(
            'event: meta\r\ndata: {"tier":"standard","effective_model":"Qwen 3.8 Flash Next (4Bit)","thinking_enabled":true,"web_search_used":false,"quota":{}}\r\n\r\n'
          )
        );
        controller.enqueue(
          encoder.encode('event: status\ndata: {"phase":"searching","query":"NAL news"}\n\n')
        );
        controller.enqueue(encoder.encode('event: status\ndata: null\n\n'));
        controller.enqueue(encoder.encode('event: thinking\ndata: null\n\n'));
        controller.enqueue(encoder.encode('event: thinking\ndata: {"delta":"plan"}\n\n'));
        controller.enqueue(encoder.encode('event: content\ndata: {"delta":"hello"}\n\n'));
        controller.enqueue(encoder.encode('event: done\ndata: {}\n\n'));
        controller.close();
      },
    });

    const postSpy = vi.spyOn(apiClient, 'post').mockResolvedValueOnce({
      data: sseStream,
      status: 200,
    });

    const statuses: Array<{ phase: string; query?: string }> = [];
    const thinking: string[] = [];
    const content: string[] = [];
    let doneCalled = false;

    await streamGuestChat(
      {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'hi' }],
      },
      {
        onStatus: (s) => statuses.push(s),
        onThinking: (d) => thinking.push(d),
        onContent: (d) => content.push(d),
        onDone: () => {
          doneCalled = true;
        },
      }
    );

    expect(postSpy).toHaveBeenCalledWith(
      '/chat',
      {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'hi' }],
      },
      { responseType: 'stream', signal: undefined }
    );
    expect(statuses).toEqual([{ phase: 'searching', query: 'NAL news' }]);
    expect(thinking.join('')).toBe('plan');
    expect(content.join('')).toBe('hello');
    expect(doneCalled).toBe(true);
    postSpy.mockRestore();
  });

  it('maps Axios ReadableStream JSON errors to GuestApiError with code and quota', async () => {
    const encoder = new TextEncoder();
    const errStream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(
          encoder.encode(
            JSON.stringify({
              code: 'turnstile_required',
              message: 'Please complete verification',
            })
          )
        );
        controller.close();
      },
    });

    const postSpy = vi.spyOn(apiClient, 'post').mockRejectedValueOnce({
      isAxiosError: true,
      message: 'Request failed with status code 403',
      response: { status: 403, data: errStream },
    });

    await expect(
      streamGuestChat(
        {
          model: 'Qwen 3.8 Flash Next (4Bit)',
          messages: [{ role: 'user', content: 'hi' }],
          webSearch: false,
        },
        {}
      )
    ).rejects.toMatchObject({
      name: 'GuestApiError',
      status: 403,
      code: 'turnstile_required',
    } satisfies Partial<GuestApiError>);

    postSpy.mockRestore();
  });
});
