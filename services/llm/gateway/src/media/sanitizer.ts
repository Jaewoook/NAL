import sharp from 'sharp';
import type { ImageUploadConfig } from '../config/config.js';

export interface SanitizedImage {
  dataUri: string;
  mimeType: 'image/jpeg' | 'image/png';
  width: number;
  height: number;
}

const PNG_MAGIC = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a] as const;

function hasAllowedMagicBytes(raw: Buffer): boolean {
  const len = raw.byteLength;

  // JPEG
  if (len >= 3 && raw[0] === 0xff && raw[1] === 0xd8 && raw[2] === 0xff) {
    return true;
  }

  // PNG
  if (len >= 8) {
    let isPng = true;
    for (let i = 0; i < PNG_MAGIC.length; i++) {
      if (raw[i] !== PNG_MAGIC[i]) {
        isPng = false;
        break;
      }
    }
    if (isPng) {
      return true;
    }
  }

  // WebP
  if (
    len >= 12 &&
    raw.toString('ascii', 0, 4) === 'RIFF' &&
    raw.toString('ascii', 8, 12) === 'WEBP'
  ) {
    return true;
  }

  return false;
}

export async function sanitizeImage(raw: Buffer, cfg: ImageUploadConfig): Promise<SanitizedImage> {
  if (raw.byteLength === 0) {
    throw new Error('Empty image buffer');
  }

  if (raw.byteLength > cfg.max_bytes) {
    throw new Error(`Image exceeds max_bytes limit (${cfg.max_bytes})`);
  }

  if (!hasAllowedMagicBytes(raw)) {
    throw new Error('Unsupported image format');
  }

  const maxSourceDim = cfg.max_source_dimension ?? cfg.max_source_pixels;
  const limitInputPixels = maxSourceDim * maxSourceDim;
  const meta = await sharp(raw, { limitInputPixels, failOn: 'error' }).metadata();

  const format = meta.format ?? '';
  if (format !== 'jpeg' && format !== 'png' && format !== 'webp') {
    throw new Error('Unsupported image format');
  }

  if (
    meta.width === undefined ||
    meta.height === undefined ||
    meta.width <= 0 ||
    meta.height <= 0
  ) {
    throw new Error('Could not determine image dimensions');
  }

  if (meta.width > maxSourceDim || meta.height > maxSourceDim) {
    throw new Error('Image dimensions exceed max_source_pixels limit');
  }

  const pipeline = sharp(raw, { limitInputPixels, failOn: 'error' }).rotate().resize({
    width: cfg.max_dimension,
    height: cfg.max_dimension,
    fit: 'inside',
    withoutEnlargement: true,
  });

  // Preserve transparency for BOTH alpha-bearing PNG and WebP inputs: browser
  // Canvas toBlob('image/webp') uploads would otherwise flatten onto black JPEG.
  if ((format === 'png' || format === 'webp') && meta.hasAlpha === true) {
    const { data, info } = await pipeline
      .png({ compressionLevel: 8 })
      .toBuffer({ resolveWithObject: true });
    return {
      dataUri: `data:image/png;base64,${data.toString('base64')}`,
      mimeType: 'image/png',
      width: info.width,
      height: info.height,
    };
  }

  const { data, info } = await pipeline.jpeg({ quality: 85 }).toBuffer({ resolveWithObject: true });
  return {
    dataUri: `data:image/jpeg;base64,${data.toString('base64')}`,
    mimeType: 'image/jpeg',
    width: info.width,
    height: info.height,
  };
}
