// node-daemon/executors/cua_driver.mjs — F17-Δ5 #20:
// Optional Computer-Use sidecar adapter (opt-in via runner label cap:computer-use)
// with resolution clamping (1568px long-edge) and inverse coordinate mapping.

export const CUA_REQUIRED_LABEL = 'cap:computer-use';
export const DEFAULT_MAX_LONG_EDGE = 1568;

export function isCuaAllowed(labels = []) {
  return Array.isArray(labels) && labels.some((l) => String(l).trim().toLowerCase() === CUA_REQUIRED_LABEL);
}

export function clampFrameDimensions(width, height, maxLongEdge = DEFAULT_MAX_LONG_EDGE) {
  const w = Math.max(1, Number(width) || 1);
  const h = Math.max(1, Number(height) || 1);
  const longEdge = Math.max(w, h);
  if (longEdge <= maxLongEdge) {
    return { sourceWidth: w, sourceHeight: h, scaledWidth: w, scaledHeight: h, scale: 1 };
  }
  const scale = maxLongEdge / longEdge;
  return {
    sourceWidth: w,
    sourceHeight: h,
    scaledWidth: Math.round(w * scale),
    scaledHeight: Math.round(h * scale),
    scale,
  };
}

export function mapPointerBack(scaledX, scaledY, meta) {
  const sx = Math.max(0, Math.min(meta.scaledWidth, Number(scaledX) || 0));
  const sy = Math.max(0, Math.min(meta.scaledHeight, Number(scaledY) || 0));
  const inv = meta.scale > 0 ? 1 / meta.scale : 1;
  return {
    x: Math.round(Math.max(0, Math.min(meta.sourceWidth, sx * inv))),
    y: Math.round(Math.max(0, Math.min(meta.sourceHeight, sy * inv))),
  };
}
