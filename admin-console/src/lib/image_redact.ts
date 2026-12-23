// admin-console/src/lib/image_redact.ts — F17-Δ5 #19:
// Client-side screen region crop & redaction markup helpers before upload.

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export function clampRect(r: Rect, boundsWidth: number, boundsHeight: number): Rect {
  const x = Math.max(0, Math.min(boundsWidth, r.x));
  const y = Math.max(0, Math.min(boundsHeight, r.y));
  const maxW = Math.max(0, boundsWidth - x);
  const maxH = Math.max(0, boundsHeight - y);
  return {
    x: Math.round(x),
    y: Math.round(y),
    width: Math.round(Math.max(0, Math.min(maxW, r.width))),
    height: Math.round(Math.max(0, Math.min(maxH, r.height))),
  };
}

export function translateRedactRectsToCrop(crop: Rect, masks: Rect[]): Rect[] {
  return masks
    .map((m) => {
      const x1 = Math.max(0, m.x - crop.x);
      const y1 = Math.max(0, m.y - crop.y);
      const x2 = Math.min(crop.width, m.x + m.width - crop.x);
      const y2 = Math.min(crop.height, m.y + m.height - crop.y);
      return {
        x: Math.round(x1),
        y: Math.round(y1),
        width: Math.round(Math.max(0, x2 - x1)),
        height: Math.round(Math.max(0, y2 - y1)),
      };
    })
    .filter((m) => m.width > 0 && m.height > 0);
}
