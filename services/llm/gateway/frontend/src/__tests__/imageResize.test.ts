import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  CLIENT_MAX_RAW_IMAGE_BYTES,
  computeScaledDimensions,
  prepareImageForUpload,
} from '../utils/imageResize';

function makeFakeFile(sizeBytes: number, type: string, name = 'photo.jpg'): File {
  const file = new File(['x'], name, { type });
  Object.defineProperty(file, 'size', { value: sizeBytes });
  return file;
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('computeScaledDimensions', () => {
  it('scales landscape and portrait images down while preserving aspect ratio', () => {
    expect(computeScaledDimensions(4000, 3000, 1024)).toEqual({ width: 1024, height: 768 });
    expect(computeScaledDimensions(3000, 4000, 1024)).toEqual({ width: 768, height: 1024 });
  });

  it('never upscales images smaller than maxDimension', () => {
    expect(computeScaledDimensions(640, 480, 1024)).toEqual({ width: 640, height: 480 });
  });
});

describe('prepareImageForUpload', () => {
  it('rejects empty files, files over 20 MB, and unsupported MIME types', async () => {
    await expect(prepareImageForUpload(makeFakeFile(0, 'image/jpeg'))).rejects.toThrow('empty');
    await expect(
      prepareImageForUpload(makeFakeFile(CLIENT_MAX_RAW_IMAGE_BYTES + 1, 'image/jpeg'))
    ).rejects.toThrow('20 MB');
    await expect(
      prepareImageForUpload(makeFakeFile(1024, 'image/svg+xml', 'x.svg'))
    ).rejects.toThrow('Unsupported image type');
  });

  it('accepts a 12 MB phone photo, scales to 1024px, draws before closing bitmap, and encodes WebP', async () => {
    const callOrder: string[] = [];
    const closeSpy = vi.fn(() => {
      callOrder.push('close');
    });
    const fakeBitmap = {
      width: 4000,
      height: 3000,
      close: closeSpy,
    };
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(fakeBitmap));

    const drawImageSpy = vi.fn(() => {
      callOrder.push('drawImage');
    });
    const toDataURLSpy = vi.fn().mockReturnValue('data:image/webp;base64,UklGRh4=');
    const fakeCanvas = {
      width: 0,
      height: 0,
      getContext: vi.fn().mockReturnValue({ drawImage: drawImageSpy }),
      toDataURL: toDataURLSpy,
    };
    vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
      if (tag === 'canvas') {
        return fakeCanvas as unknown as HTMLCanvasElement;
      }
      return document.createElement(tag);
    }) as typeof document.createElement);

    const file = makeFakeFile(12 * 1024 * 1024, 'image/jpeg');
    const result = await prepareImageForUpload(file, {
      maxDimension: 1024,
      maxOutputBytes: 5 * 1024 * 1024,
    });

    expect(fakeCanvas.width).toBe(1024);
    expect(fakeCanvas.height).toBe(768);
    expect(callOrder).toEqual(['drawImage', 'close']);
    expect(result).toEqual({
      previewUrl: 'data:image/webp;base64,UklGRh4=',
      base64: 'UklGRh4=',
    });
  });

  it('falls back to JPEG and steps down quality when high quality exceeds maxOutputBytes', async () => {
    const fakeBitmap = { width: 1024, height: 1024, close: vi.fn() };
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(fakeBitmap));

    const bigPayload = 'A'.repeat(400);
    const smallPayload = 'B'.repeat(40);
    const toDataURLSpy = vi
      .fn()
      // WebP unsupported -> browser returns PNG
      .mockReturnValueOnce(`data:image/png;base64,${bigPayload}`)
      // JPEG q=0.85 still too big
      .mockReturnValueOnce(`data:image/jpeg;base64,${bigPayload}`)
      // JPEG q=0.72 fits
      .mockReturnValueOnce(`data:image/jpeg;base64,${smallPayload}`);

    const fakeCanvas = {
      width: 0,
      height: 0,
      getContext: vi.fn().mockReturnValue({ drawImage: vi.fn() }),
      toDataURL: toDataURLSpy,
    };
    vi.spyOn(document, 'createElement').mockReturnValue(
      fakeCanvas as unknown as HTMLCanvasElement
    );

    const file = makeFakeFile(1024, 'image/png', 'shot.png');
    const result = await prepareImageForUpload(file, {
      maxDimension: 1024,
      maxOutputBytes: 100,
    });

    expect(toDataURLSpy).toHaveBeenNthCalledWith(1, 'image/webp', 0.85);
    expect(toDataURLSpy).toHaveBeenNthCalledWith(2, 'image/jpeg', 0.85);
    expect(toDataURLSpy).toHaveBeenNthCalledWith(3, 'image/jpeg', 0.72);
    expect(result.base64).toBe(smallPayload);
  });
});
