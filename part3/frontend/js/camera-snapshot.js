export const SNAPSHOT_REFRESH_MS = 30000;

export function refreshSnapshotImage(img, snapshotUrl, win = globalThis) {
  if (!img || !snapshotUrl) return;

  const url = new win.URL(snapshotUrl, win.location.href);
  url.searchParams.set("t", String(Date.now()));
  // A hidden lazy image needs eager loading for the retry.
  if (img.hidden) img.loading = "eager";
  img.src = url.toString();
}

const fallbacks = new WeakMap();

export function handleSnapshotError({ target: image }) {
  if (image.tagName !== "IMG" || fallbacks.has(image)) return;

  const fallback = image.ownerDocument.createElement("div");
  fallback.className = "camera-placeholder";
  fallback.textContent = "Snapshot unavailable";
  image.after(fallback);
  image.hidden = true;
  fallbacks.set(image, fallback);
}

export function handleSnapshotLoad({ target: image }) {
  const fallback = fallbacks.get(image);
  if (!fallback) return;

  fallback.remove();
  image.hidden = false;
  fallbacks.delete(image);
}
