export function isStreamable(camera) {
  // Both are played over /ws/video (AD-19). Without MediaMTX a camera is
  // "online" while its image health from Part 1 is available, else
  // "unknown".
  return camera.status === "online" || camera.status === "unknown";
}

export function updateCameraPreview(
  thumb,
  camera,
  selected,
  renderPreview,
  renderStream,
) {
  // The live player is a <video> fed over /ws/video.
  const hasPlayer = Boolean(thumb.querySelector("video"));

  if (selected && isStreamable(camera)) {
    if (!hasPlayer) {
      thumb.innerHTML = renderStream(camera);
    }
    return;
  }

  const expected = renderPreview(camera);
  const hasImage = Boolean(thumb.querySelector("img"));

  if (
    hasPlayer ||
    (hasImage && !camera.snapshot_url) ||
    (!hasImage && thumb.innerHTML !== expected)
  ) {
    thumb.innerHTML = expected;
  }
}
