// Per-page screenshot capture and baseline comparison helper for tests/ui.
// Pixelmatch-free: uses Playwright's native fullPage + mask screenshot and
// pure-Node zlib PNG decoding to compare against tests/ui/baselines/<project>/<slug>.png.

const fs = require('fs');
const path = require('path');
const zlib = require('zlib');
const { waitForBodyReady } = require('./waits');

const BASELINES_DIR = path.resolve(__dirname, '..', '..', 'baselines');
const DEFAULT_MAX_DIFF_PIXEL_RATIO = 0.01;
const DEFAULT_MASK_SELECTOR = 'time, [data-volatile]';
const ANIMATION_DISABLE_CSS = [
  '*, *::before, *::after {',
  '  animation-duration: 0s !important;',
  '  animation-delay: 0s !important;',
  '  transition-duration: 0s !important;',
  '  transition-delay: 0s !important;',
  '  caret-color: transparent !important;',
  '}',
].join('\n');

/**
 * Convert a route path or step name into a filesystem-safe slug.
 */
function slugify(name) {
  const raw = String(name || 'page')
    .trim()
    .replace(/^\/+/, '')
    .replace(/[^a-zA-Z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .toLowerCase();
  return raw || 'index';
}

/**
 * Wait for fonts, absence of loading spinners/skeletons, and disable animations.
 */
async function waitForPageVisualReady(page, opts = {}) {
  const timeout = opts.timeout || 10000;
  await waitForBodyReady(page, { timeout });
  await page
    .waitForFunction(
      async () => {
        if (document.fonts && document.fonts.ready) {
          await document.fonts.ready;
        }
        const spinners = document.querySelectorAll(
          '.animate-spin, .animate-pulse, [data-testid="loading"], [aria-busy="true"]'
        );
        for (const el of spinners) {
          const rect = el.getBoundingClientRect();
          if (rect.width > 0 && rect.height > 0) return false;
        }
        return true;
      },
      undefined,
      { timeout }
    )
    .catch(() => {});
  await page.addStyleTag({ content: ANIMATION_DISABLE_CSS }).catch(() => {});
}

/**
 * Minimal pure-Node PNG decoder (8-bit RGB/RGBA/Grayscale/Grayscale+Alpha, non-interlaced).
 * Returns { width, height, channels, data } where data is a Uint8Array of raw pixels.
 */
function decodePng(buf) {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  if (buf.length < 8 || !buf.subarray(0, 8).equals(sig)) {
    throw new Error('Invalid PNG signature');
  }
  let offset = 8;
  let width = 0;
  let height = 0;
  let bitDepth = 0;
  let colorType = 0;
  const idatChunks = [];

  while (offset + 12 <= buf.length) {
    const length = buf.readUInt32BE(offset);
    const type = buf.subarray(offset + 4, offset + 8).toString('ascii');
    const dataStart = offset + 8;
    const dataEnd = dataStart + length;
    if (dataEnd + 4 > buf.length) break;

    if (type === 'IHDR') {
      width = buf.readUInt32BE(dataStart);
      height = buf.readUInt32BE(dataStart + 4);
      bitDepth = buf[dataStart + 8];
      colorType = buf[dataStart + 9];
    } else if (type === 'IDAT') {
      idatChunks.push(buf.subarray(dataStart, dataEnd));
    } else if (type === 'IEND') {
      break;
    }
    offset = dataEnd + 4;
  }

  if (bitDepth !== 8) {
    throw new Error(`Unsupported PNG bit depth: ${bitDepth}`);
  }
  const channelsByType = { 0: 1, 2: 3, 4: 2, 6: 4 };
  const channels = channelsByType[colorType];
  if (!channels) {
    throw new Error(`Unsupported PNG color type: ${colorType}`);
  }

  const inflated = zlib.inflateSync(Buffer.concat(idatChunks));
  const stride = width * channels;
  const out = new Uint8Array(height * stride);

  function paeth(a, b, c) {
    const p = a + b - c;
    const pa = Math.abs(p - a);
    const pb = Math.abs(p - b);
    const pc = Math.abs(p - c);
    if (pa <= pb && pa <= pc) return a;
    if (pb <= pc) return b;
    return c;
  }

  let inPos = 0;
  for (let y = 0; y < height; y++) {
    const filter = inflated[inPos++];
    const rowStart = y * stride;
    for (let x = 0; x < stride; x++) {
      const raw = inflated[inPos++];
      const a = x >= channels ? out[rowStart + x - channels] : 0;
      const b = y > 0 ? out[rowStart - stride + x] : 0;
      const c = y > 0 && x >= channels ? out[rowStart - stride + x - channels] : 0;
      let val;
      switch (filter) {
        case 0:
          val = raw;
          break;
        case 1:
          val = (raw + a) & 0xff;
          break;
        case 2:
          val = (raw + b) & 0xff;
          break;
        case 3:
          val = (raw + ((a + b) >> 1)) & 0xff;
          break;
        case 4:
          val = (raw + paeth(a, b, c)) & 0xff;
          break;
        default:
          throw new Error(`Unsupported PNG filter type: ${filter}`);
      }
      out[rowStart + x] = val;
    }
  }

  return { width, height, channels, data: out };
}

/**
 * Compare two PNG buffers and return { match, diffRatio, reason }.
 */
function comparePngBuffers(actualBuf, baselineBuf, maxDiffPixelRatio = DEFAULT_MAX_DIFF_PIXEL_RATIO) {
  if (actualBuf.equals(baselineBuf)) {
    return { match: true, diffRatio: 0, reason: '' };
  }

  const actual = decodePng(actualBuf);
  const baseline = decodePng(baselineBuf);

  if (actual.width !== baseline.width || actual.height !== baseline.height) {
    return {
      match: false,
      diffRatio: 1,
      reason: `dimensions differ: actual ${actual.width}x${actual.height} vs baseline ${baseline.width}x${baseline.height} (100.00% diff)`,
    };
  }

  const totalPixels = actual.width * actual.height;
  if (totalPixels === 0) {
    return { match: true, diffRatio: 0, reason: '' };
  }

  const chA = actual.channels;
  const chB = baseline.channels;
  const chMin = Math.min(chA, chB);
  const channelTolerance = 2;
  let diffPixels = 0;

  for (let i = 0; i < totalPixels; i++) {
    const offA = i * chA;
    const offB = i * chB;
    let differed = false;
    for (let c = 0; c < chMin; c++) {
      if (Math.abs(actual.data[offA + c] - baseline.data[offB + c]) > channelTolerance) {
        differed = true;
        break;
      }
    }
    if (differed) diffPixels++;
  }

  const diffRatio = diffPixels / totalPixels;
  const pct = (diffRatio * 100).toFixed(2);
  if (diffRatio > maxDiffPixelRatio) {
    return {
      match: false,
      diffRatio,
      reason: `screenshot diff ${pct}% exceeds max ${(maxDiffPixelRatio * 100).toFixed(2)}% (${diffPixels}/${totalPixels} pixels)`,
    };
  }
  return { match: true, diffRatio, reason: '' };
}

/**
 * Capture a full-page screenshot when SCREENSHOT_DIR, COMPARE_SCREENSHOTS=1,
 * or UPDATE_SCREENSHOTS=1 is set.
 *
 * @param {import('@playwright/test').Page} page
 * @param {object} h - harness instance from createHarness
 * @param {{ name: string, project?: string, maxDiffPixelRatio?: number, maskSelector?: string, timeout?: number }} opts
 */
async function capturePage(page, h, opts = {}) {
  const screenshotDir = process.env.SCREENSHOT_DIR || '';
  const compare = process.env.COMPARE_SCREENSHOTS === '1';
  const update = process.env.UPDATE_SCREENSHOTS === '1';

  if (!screenshotDir && !compare && !update) {
    return;
  }

  const project = opts.project || 'default';
  const slug = slugify(opts.name);
  const maxDiffPixelRatio =
    opts.maxDiffPixelRatio != null ? opts.maxDiffPixelRatio : DEFAULT_MAX_DIFF_PIXEL_RATIO;
  const maskSelector = opts.maskSelector || DEFAULT_MASK_SELECTOR;

  await waitForPageVisualReady(page, { timeout: opts.timeout });

  const pngBuf = await page.screenshot({
    fullPage: true,
    animations: 'disabled',
    mask: [page.locator(maskSelector)],
  });

  if (screenshotDir) {
    const outPath = path.join(screenshotDir, project, `${slug}.png`);
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, pngBuf);
  }

  const baselinePath = path.join(BASELINES_DIR, project, `${slug}.png`);

  if (update) {
    fs.mkdirSync(path.dirname(baselinePath), { recursive: true });
    fs.writeFileSync(baselinePath, pngBuf);
    return;
  }

  if (compare) {
    if (!fs.existsSync(baselinePath)) {
      h.assert(false, `no baseline (run with UPDATE_SCREENSHOTS=1): ${project}/${slug}.png`);
    }
    const baselineBuf = fs.readFileSync(baselinePath);
    const res = comparePngBuffers(pngBuf, baselineBuf, maxDiffPixelRatio);
    h.assert(res.match, `baseline mismatch for ${project}/${slug}.png: ${res.reason}`);
  }
}

module.exports = {
  capturePage,
  slugify,
  comparePngBuffers,
  decodePng,
};
