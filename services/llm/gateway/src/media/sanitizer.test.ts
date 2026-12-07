import sharp from 'sharp';
import { describe, expect, it } from 'vitest';
import type { ImageUploadConfig } from '../config/config.js';
import { sanitizeImage } from './sanitizer.js';

const defaultCfg: ImageUploadConfig = {
  enabled: true,
  max_per_window: 5,
  max_bytes: 5 * 1024 * 1024,
  max_dimension: 1024,
  max_source_pixels: 4096,
  max_source_dimension: 4096,
};

describe('sanitizeImage', () => {
  it('resizes a 2000x1000 JPEG to 1024x512 preserving aspect ratio', async () => {
    const buf = await sharp({
      create: { width: 2000, height: 1000, channels: 3, background: { r: 20, g: 40, b: 60 } },
    })
      .jpeg()
      .toBuffer();

    const result = await sanitizeImage(buf, defaultCfg);
    expect(result.mimeType).toBe('image/jpeg');
    expect(result.dataUri).toMatch(/^data:image\/jpeg;base64,/);
    expect(result.width).toBe(1024);
    expect(result.height).toBe(512);
  });

  it('accepts PNG with alpha and WebP buffers cleanly', async () => {
    const pngBuf = await sharp({
      create: { width: 64, height: 64, channels: 4, background: { r: 0, g: 0, b: 0, alpha: 0.5 } },
    })
      .png()
      .toBuffer();
    const pngRes = await sanitizeImage(pngBuf, defaultCfg);
    expect(pngRes.mimeType).toBe('image/png');
    expect(pngRes.width).toBe(64);

    const webpBuf = await sharp({
      create: { width: 64, height: 64, channels: 3, background: { r: 10, g: 20, b: 30 } },
    })
      .webp()
      .toBuffer();
    const webpRes = await sanitizeImage(webpBuf, defaultCfg);
    expect(webpRes.mimeType).toBe('image/jpeg');
    expect(webpRes.width).toBe(64);
  });

  it('preserves alpha by re-encoding transparent WebP as PNG', async () => {
    const transparentWebpBuf = await sharp({
      create: { width: 64, height: 64, channels: 4, background: { r: 0, g: 0, b: 0, alpha: 0.5 } },
    })
      .webp()
      .toBuffer();

    const inMeta = await sharp(transparentWebpBuf).metadata();
    expect(inMeta.format).toBe('webp');
    expect(inMeta.hasAlpha).toBe(true);

    const result = await sanitizeImage(transparentWebpBuf, defaultCfg);
    expect(result.mimeType).toBe('image/png');
    expect(result.dataUri).toMatch(/^data:image\/png;base64,/);
    expect(result.width).toBe(64);
    expect(result.height).toBe(64);

    const outBuf = Buffer.from(result.dataUri.split(',')[1] ?? '', 'base64');
    const outMeta = await sharp(outBuf).metadata();
    expect(outMeta.format).toBe('png');
    expect(outMeta.hasAlpha).toBe(true);
  });

  it('rejects SVG, PDF, and oversized payloads', async () => {
    await expect(sanitizeImage(Buffer.from('<svg onload=alert(1)>'), defaultCfg)).rejects.toThrow(
      'Unsupported image format'
    );
    await expect(sanitizeImage(Buffer.from('%PDF-1.4'), defaultCfg)).rejects.toThrow(
      'Unsupported image format'
    );

    const tinyLimitCfg: ImageUploadConfig = { ...defaultCfg, max_bytes: 50 };
    const buf = await sharp({
      create: { width: 100, height: 100, channels: 3, background: { r: 1, g: 2, b: 3 } },
    })
      .jpeg()
      .toBuffer();
    await expect(sanitizeImage(buf, tinyLimitCfg)).rejects.toThrow('exceeds max_bytes');
  });

  it('rejects decompression-bomb image dimensions exceeding max_source_pixels', async () => {
    const bombBuf = await sharp({
      create: { width: 5000, height: 5000, channels: 3, background: { r: 0, g: 0, b: 0 } },
    })
      .png()
      .toBuffer();

    await expect(sanitizeImage(bombBuf, defaultCfg)).rejects.toThrow(
      /max_source_pixels|pixel limit/i
    );
  });

  it('strips EXIF metadata on re-encode', async () => {
    const secret = 'GPS_SECRET_COORD';
    const buf = await sharp({
      create: { width: 64, height: 64, channels: 3, background: { r: 0, g: 0, b: 0 } },
    })
      .withMetadata({ exif: { IFD0: { ImageDescription: secret } } })
      .jpeg()
      .toBuffer();

    const inMeta = await sharp(buf).metadata();
    expect(inMeta.exif).toBeDefined();

    const result = await sanitizeImage(buf, defaultCfg);
    const outBuf = Buffer.from(result.dataUri.split(',')[1] ?? '', 'base64');

    expect(outBuf.toString('binary')).not.toContain(secret);
    const outMeta = await sharp(outBuf).metadata();
    expect(outMeta.exif).toBeUndefined();
  });
});
