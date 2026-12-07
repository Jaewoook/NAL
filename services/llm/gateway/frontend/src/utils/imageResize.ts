export const ALLOWED_IMAGE_MIME_TYPES = ['image/jpeg', 'image/png', 'image/webp'] as const;
export const CLIENT_MAX_RAW_IMAGE_BYTES = 20 * 1024 * 1024;
export const DEFAULT_MAX_OUTPUT_BYTES = 5 * 1024 * 1024;
export const DEFAULT_MAX_DIMENSION = 1024;

export interface PreparedImage {
  previewUrl: string;
  base64: string;
}

export interface PrepareImageOptions {
  maxDimension?: number;
  maxOutputBytes?: number;
}

export function computeScaledDimensions(
  width: number,
  height: number,
  maxDimension: number
): { width: number; height: number } {
  if (width <= 0 || height <= 0 || maxDimension <= 0) {
    return { width: Math.max(1, width), height: Math.max(1, height) };
  }

  if (Math.max(width, height) <= maxDimension) {
    return { width, height };
  }

  const scale = maxDimension / Math.max(width, height);
  return {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale)),
  };
}

function estimateBase64Bytes(base64: string): number {
  return (
    Math.floor((base64.length * 3) / 4) -
    (base64.endsWith('==') ? 2 : base64.endsWith('=') ? 1 : 0)
  );
}

export async function prepareImageForUpload(
  file: File,
  options: PrepareImageOptions = {}
): Promise<PreparedImage> {
  const { maxDimension = DEFAULT_MAX_DIMENSION, maxOutputBytes = DEFAULT_MAX_OUTPUT_BYTES } =
    options;

  if (file.size === 0) {
    throw new Error('That image appears to be empty.');
  }

  if (file.size > CLIENT_MAX_RAW_IMAGE_BYTES) {
    throw new Error('Image is too large. Please choose an image under 20 MB.');
  }

  if (!ALLOWED_IMAGE_MIME_TYPES.includes(file.type as (typeof ALLOWED_IMAGE_MIME_TYPES)[number])) {
    throw new Error('Unsupported image type. Please upload a JPEG, PNG, or WebP.');
  }

  let bitmap: ImageBitmap | undefined;
  let objectUrl: string | undefined;

  const canvas = document.createElement('canvas');

  try {
    let srcWidth: number;
    let srcHeight: number;
    let source: CanvasImageSource;

    if (typeof createImageBitmap === 'function') {
      bitmap = await createImageBitmap(file);
      srcWidth = bitmap.width;
      srcHeight = bitmap.height;
      source = bitmap;
    } else {
      const url = URL.createObjectURL(file);
      objectUrl = url;
      const image = new Image();
      await new Promise<void>((resolve, reject) => {
        image.onload = () => resolve();
        image.onerror = () => reject(new Error('Could not read that image. Please try again.'));
        image.src = url;
      });
      srcWidth = image.naturalWidth || image.width;
      srcHeight = image.naturalHeight || image.height;
      source = image;
    }

    const { width, height } = computeScaledDimensions(srcWidth, srcHeight, maxDimension);
    canvas.width = width;
    canvas.height = height;

    const ctx = canvas.getContext('2d');
    if (!ctx) {
      throw new Error('Could not process that image in your browser.');
    }
    ctx.drawImage(source, 0, 0, width, height);
  } finally {
    if (bitmap) {
      bitmap.close();
    }
    if (objectUrl) {
      URL.revokeObjectURL(objectUrl);
    }
  }

  const qualityLadder = [0.85, 0.72, 0.55];
  let mimeType = 'image/webp';
  let firstAttempt = true;

  for (const quality of qualityLadder) {
    let dataUrl: string;
    if (firstAttempt) {
      dataUrl = canvas.toDataURL('image/webp', quality);
      if (!dataUrl.startsWith('data:image/webp')) {
        mimeType = 'image/jpeg';
        dataUrl = canvas.toDataURL('image/jpeg', quality);
      }
      firstAttempt = false;
    } else {
      dataUrl = canvas.toDataURL(mimeType, quality);
    }

    const commaIndex = dataUrl.indexOf(',');
    if (commaIndex < 0) {
      continue;
    }
    const base64 = dataUrl.slice(commaIndex + 1);
    if (base64.length > 0 && estimateBase64Bytes(base64) <= maxOutputBytes) {
      return { previewUrl: dataUrl, base64 };
    }
  }

  throw new Error(
    'Could not compress image under the upload size limit. Please choose a smaller image.'
  );
}
