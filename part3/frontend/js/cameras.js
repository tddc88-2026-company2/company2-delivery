import { API_BASE, getJson, markHealthPeriodSeen } from "./api.js";
import { esc } from "./format.js";
import { updateCameraPreview, isStreamable } from "./camera-preview.js";
import {
  handleSnapshotError,
  handleSnapshotLoad,
  SNAPSHOT_REFRESH_MS,
  refreshSnapshotImage,
} from "./camera-snapshot.js";
import { healthFlag, healthFor, healthPanel } from "./camera-health.js";
import {
  healthOverview,
  onHealthChange,
  periodsLoader,
  refreshHealth,
} from "./health-store.js";
import { replaceIfChanged } from "./health-header.js";
import {
  closeOptics,
  initCameraOptics,
  isOpticsOpen,
  openOptics,
  opticsHandlesEscape,
  opticsPanelMarkup,
} from "./camera-optics.js";
import {
  CAMERA_FEED_LIMIT,
  createCameraFeed,
  liveAnomaliesHtml,
  liveEventLogLink,
} from "./camera-anomalies.js";
import { onAnomalySelect } from "./anomaly-select.js";
import { highlight } from "./live-anomalies.js";
import { livePlaceShapes, mountLivePlaces } from "./live-places.js";

/* global AbortController, MediaSource, URL, WebSocket, setTimeout */

// Per-camera state maps for MSE video streaming
const mediaSources = new Map();
const segmentQueues = new Map();
const sourceBuffers = new Map();
const reconnectTimers = new WeakMap();
const VIDEO_RECONNECT_MS = 5000;
// The live video plays what it has buffered at normal speed, so a stall
// (a hidden tab, where the browser pauses a muted video, a slow network
// or decoder) would leave it behind for good. The player jumps
// back near the newest video when it is too far behind it.
//
// ffmpeg writes one fragment per keyframe, so new video arrives in steps
// of one GOP, which the camera sets. A fragment reaches the browser as
// several WebSocket pieces, each its own "updateend" (Chromium shows a
// piece's frames at once), so growth less than BURST_GAP_MS after the
// previous growth belongs to the same step. The GOP is the second-longest
// of the last STEP_WINDOW steps: one backlog flushed after a network stall
// is a single long step and does not count. A GOP of any length counts
// once it is at least two of those steps; a single long GOP among short
// ones is taken as a backlog, so the player freezes for it and then jumps.
//
// The player jumps when it is more than the GOP plus LATE_FRAGMENT_S
// behind the newest video, and at least MAX_LIVE_LAG_S, so a fragment
// that arrives up to LATE_FRAGMENT_S late does not make it jump. It lands
// one GOP, and at least LIVE_EDGE_MARGIN_S, before the newest video, so
// it has a GOP to play while the next fragment arrives.
// The cost is a delay of up to one GOP plus LATE_FRAGMENT_S.
export const MAX_LIVE_LAG_S = 1.5;
export const LATE_FRAGMENT_S = 1;
export const LIVE_EDGE_MARGIN_S = 0.3;
export const STEP_WINDOW = 8;
export const BURST_GAP_MS = 200;
// Video more than KEPT_VIDEO_S plus one GOP behind the playhead is removed
// from the buffer, at most every TRIM_STEP_S, so a long session does not
// keep the whole stream in memory. SourceBuffer.remove() removes up to the
// next keyframe after its end, so the end must be a GOP further back:
// otherwise, with a GOP longer than KEPT_VIDEO_S, the GOP being played
// could be removed and the video would freeze.
export const KEPT_VIDEO_S = 10;
const TRIM_STEP_S = 20;

// Where the playhead should jump to be live again, or null when it is
// close enough to the newest buffered video (or nothing is buffered).
// gop is the camera's GOP as the recent steps show it, in seconds. The
// target stays inside the last buffered range, so it is never in a gap.
export function liveEdgeTarget(video, gop = 0) {
  const buffered = video.buffered;
  if (!buffered?.length) return null;
  const last = buffered.length - 1;
  const newest = buffered.end(last);
  const limit = Math.max(MAX_LIVE_LAG_S, gop + LATE_FRAGMENT_S);
  if (newest - video.currentTime <= limit) return null;
  const landing = Math.max(LIVE_EDGE_MARGIN_S, gop);
  return Math.max(newest - landing, buffered.start(last));
}

// The GOP the recent steps show: the second-longest of them, so that one
// flushed backlog does not count. A single step is the first fragment of
// the stream, so it is the GOP; with none it is 0.
export function recentGop(steps) {
  const sorted = [...steps].sort((a, b) => b - a);
  return sorted[1] ?? sorted[0] ?? 0;
}

// The range of old video to remove from the buffer, or null. gop is the
// camera's GOP as the recent steps show it, in seconds.
export function staleRange(video, gop = 0) {
  const buffered = video.buffered;
  if (!buffered?.length) return null;
  const start = buffered.start(0);
  const end = video.currentTime - KEPT_VIDEO_S - gop;
  return end - start >= TRIM_STEP_S ? { start, end } : null;
}

// A player says "No signal" instead of staying a black box or a frozen
// picture when its first picture has not come this long after it
// started: after joining, ffmpeg sends one fragment per keyframe, so up to
// about two GOPs pass before a picture can be shown.
const FIRST_PICTURE_MS = 10000;
// ...or when its picture has not moved on for this long. Once it plays,
// the buffer holds a GOP ahead, so a long GOP does not stall it.
const STALLED_MS = 6000;
const noSignalTimers = new WeakMap();
// Aborts the listeners a stream added to its player, when it stops, so
// that retries do not pile them up.
const streamListeners = new WeakMap();

let grid;
let back;
let view;

let cameras = [];
let selectedId = null;
let refreshing = false;
let rendered = false;
// The open camera's image health periods: undefined while loading, null
// when they could not be loaded (story T1-19).
let selectedPeriods;
// A camera UUID, or a camera's dashboard id, to open once the camera list
// has loaded.
let pendingCameraId = null;
let pendingId = null;
// The open camera's zones and lines over its live video: the
// camera they belong to, their shapes once loaded, and whether the user
// chose to show them. They start hidden for each camera opened.
let places = { cameraId: null, shapes: null, visible: false };
let removePlaces = () => {};
// Called with a camera's id when its "Zones & lines" button is clicked.
let onOpenZones = () => {};
// Called with the open camera's UUID when "See all in Event log" under its
// live anomalies is clicked.
let onOpenEventLog = () => {};
// Called with the camera the user opened, or null for all cameras, so the
// URL names it (T3-17). replace is true when an unknown camera in the URL
// is dropped, which adds no history entry.
let onChoose = () => {};

// Opens the camera with this id, or all cameras, as the user chose. A
// camera's view is a page of its own (T3-17), so "← All cameras" adds an
// entry and Back opens the camera again. The detail panel is not a page:
// closing it goes back instead (see setQueryIdInUrl in js/router.js).
function chooseCamera(id) {
  selectCamera(id);
  onChoose(id, false);
}

// The open camera's live anomalies, beside its video (T3-28).
const feed = createCameraFeed({
  load: (cameraId) =>
    getJson(
      `/anomalies?camera_id=${encodeURIComponent(cameraId)}&limit=${CAMERA_FEED_LIMIT}`,
    ),
  render: renderFeed,
});

function renderFeed(state, newId) {
  const slot = grid?.querySelector(".camcard.expanded .live-anomaly-slot");
  if (!slot) return;
  slot.innerHTML = liveAnomaliesHtml(state);
  // The link beside the heading only changes when the list appears or
  // goes, so a push does not take the focus from it.
  const link = grid.querySelector(".camcard.expanded .live-event-log");
  if (link) replaceIfChanged(link, liveEventLogLink(state));
  if (!newId) return;
  const row = [...slot.querySelectorAll(".live-card")].find(
    (el) => el.dataset.anomalyId === newId,
  );
  if (row) highlight(row);
}

function cameraHealth(camera) {
  return healthFor(healthOverview(), camera.camera_id);
}

// WebSocket URL of a camera's live video (/ws/video/{camera_id} in
// part3/backend/main.py), through the same /api proxy as every other
// request to Part 3, as feedUrl() in js/live-anomalies.js.
function wsVideoUrl(camera, loc = globalThis.location) {
  const scheme = loc.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${loc.host}${API_BASE}/ws/video/${encodeURIComponent(camera.id)}`;
}

// Exported for the tests, like createVideoElement and the two maps below.
export { wsVideoUrl };

export function statusLabel(camera) {
  return (
    { online: "Online", offline: "Offline", connecting: "Connecting" }[
      camera.status
    ] || "Unknown"
  );
}

// The open camera's status, told by its player. signal is the
// player's: "connecting" until its first picture, "live" while its picture
// moves on, "none" when none came or the picture stopped. Whatever the
// status says, online or unknown, the player knows whether video comes.
// Without a player nothing is known about the video, so the status is
// the camera's own.
export function playerLabel(camera, signal) {
  if (signal && isStreamable(camera)) {
    const label = { connecting: "Connecting", live: "Live", none: "No signal" }[
      signal
    ];
    if (label) return label;
  }
  return statusLabel(camera);
}

// A video camera struck through, as the icon where there is no picture.
// Each <path> is closed as the browser writes it back, so the placeholder
// compares equal at every poll and is not rewritten.
const NO_SIGNAL_ICON = `<svg class="video-signal-icon" viewBox="0 0 24 24" width="40" height="40" aria-hidden="true"><path d="M15 10.5 21 7v10l-6-3.5V16a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2z"></path><path d="M2 2l20 20"></path></svg>`;

// The note over the player while it has no picture, as markup. waiting
// is whether the player still waits for video: its WebSocket is open or
// it will open a new one. Not once Part 3 has said that it will not
// stream the camera.
export function signalNote(signal, waiting = true) {
  if (signal === "connecting") return "<b>Connecting…</b>";
  if (signal !== "none") return "";
  const wait = waiting ? "<span>Waiting for video</span>" : "";
  return `${NO_SIGNAL_ICON}<b>No signal</b>${wait}`;
}

// Shows the player's signal on its note and on the card's status.
function showSignal(videoElement, camera, signal) {
  videoElement._signal = signal;
  const note = videoElement.parentElement?.querySelector?.(".video-signal");
  if (note) {
    note.hidden = signal === "live";
    const waiting = Boolean(
      videoElement._ws || reconnectTimers.has(videoElement),
    );
    // Only when it changes: the note is a live region, and a screen
    // reader may read it out at every write.
    const html = signalNote(signal, waiting);
    if (note._shown !== html) {
      note._shown = html;
      note.innerHTML = html;
    }
  }
  const card = videoElement.closest?.(".camcard");
  if (!card) return;
  const current = cameras.find((c) => c.id === camera.id) ?? camera;
  setBadges(card, playerLabel(current, signal));
}

// A status of "No signal" says nothing the note over the player does not
// already say, so it is left out.
function hideBadge(label) {
  return label === "No signal";
}

function setBadges(card, label) {
  for (const badge of card.querySelectorAll(".badge")) {
    badge.textContent = label;
    // Green while pictures come, as the header's count when all are online.
    if (label === "Live") badge.dataset.state = "live";
    else delete badge.dataset.state;
    badge.hidden = hideBadge(label);
  }
}

export function snapshotMarkup(camera) {
  if (!camera.snapshot_url) {
    // Without a player nothing is known about the video, and a snapshot
    // is also missing while video works (snapshots turned off, a camera
    // without a UUID). "No image" is true either way, and looks as
    // the open camera's player does without a picture.
    const label =
      camera.status === "offline"
        ? "Camera offline"
        : camera.status === "online" || camera.status === "connecting"
          ? statusLabel(camera)
          : "No image";
    const icon = label === "Camera offline" || label === "No image";
    return `<div class="camera-placeholder">${icon ? NO_SIGNAL_ICON : ""}${esc(label)}</div>`;
  }

  return `<img src="${esc(camera.snapshot_url)}" alt="Snapshot from ${esc(camera.name)}" loading="lazy" />`;
}

export function createVideoElement() {
  const video = document.createElement("video");
  video.controls = false;
  video.muted = true;
  video.autoplay = true;
  video.playsInline = true;
  video.style.width = "100%";
  video.style.height = "100%";
  video.style.objectFit = "cover";
  return video;
}

export function startVideoStream(camera, videoElement) {
  const cameraId = camera.id;
  const wsUrl = wsVideoUrl(camera);

  // Clean up any existing stream for this camera, and close a WebSocket
  // this player already has, so that it is not left streaming.
  stopVideoStream(videoElement);
  if (mediaSources.has(cameraId)) {
    cleanupVideoStream(cameraId);
  }

  const mediaSource = new MediaSource();
  mediaSources.set(cameraId, mediaSource);
  // This stream's own queue and buffer, so a closing WebSocket of an
  // earlier stream cannot append to or clean up this one.
  const queue = [];
  segmentQueues.set(cameraId, queue);
  let sourceBuffer = null;
  const url = URL.createObjectURL(mediaSource);
  videoElement.src = url;

  // Appends in arrival order, one piece at a time. A piece that arrives
  // between the end of an append and its "updateend" event must not jump
  // the queue: fMP4 bytes out of order fail in the browser's parser
  // (CHUNK_DEMUXER_ERROR_APPEND_FAILED) and stop the video for good.
  function appendNext() {
    if (!sourceBuffer || sourceBuffer.updating || queue.length === 0) return;
    try {
      sourceBuffer.appendBuffer(queue[0]);
      queue.shift();
    } catch (e) {
      console.error("Error appending buffer for", cameraId, e);
    }
  }

  // How much the newest buffered video grew in each recent burst of
  // "updateend"s: one fragment, so about one GOP of the camera.
  const steps = [];
  let lastNewest = null;
  let lastGrowthAt = -Infinity;
  function noteStep() {
    const buffered = videoElement.buffered;
    if (!buffered?.length) return;
    const newest = buffered.end(buffered.length - 1);
    if (lastNewest !== null && newest > lastNewest) {
      // Monotonic: a corrected system clock must not split or merge a step.
      const now = globalThis.performance.now();
      const growth = newest - lastNewest;
      if (steps.length && now - lastGrowthAt < BURST_GAP_MS) {
        steps[steps.length - 1] += growth;
      } else {
        steps.push(growth);
        if (steps.length > STEP_WINDOW) steps.shift();
      }
      lastGrowthAt = now;
    }
    lastNewest = newest;
  }

  // Jumps to the newest video when the player has fallen behind.
  function catchUp() {
    if (videoElement._ws !== ws) return;
    const target = liveEdgeTarget(videoElement, recentGop(steps));
    if (target !== null) videoElement.currentTime = target;
  }

  // Removes old video from the buffer. True when a removal started; the
  // next piece is then appended on its "updateend".
  function trimBuffer() {
    if (!sourceBuffer || sourceBuffer.updating) return false;
    const range = staleRange(videoElement, recentGop(steps));
    if (!range) return false;
    try {
      sourceBuffer.remove(range.start, range.end);
      return true;
    } catch (e) {
      console.warn("Could not trim the video buffer for", cameraId, e);
      return false;
    }
  }

  function onUpdateEnd() {
    noteStep();
    catchUp();
    if (!trimBuffer()) appendNext();
  }

  // A hidden tab pauses the video; shown again, it continues live.
  function onVisibilityChange() {
    if (document.visibilityState !== "visible") return;
    catchUp();
    if (videoElement.paused && videoElement._ws === ws) {
      videoElement.play().catch(() => {});
    }
  }

  // This stream's listeners on the player, removed when it stops.
  const listeners = new AbortController();
  streamListeners.set(videoElement, listeners);

  // One bad fragment stops a media element for good. Start a new stream,
  // which begins at the next keyframe, instead of freezing.
  videoElement.addEventListener(
    "error",
    () => {
      if (videoElement._ws !== ws || videoElement.src !== url) return;
      console.warn("Video error for", cameraId, "- restarting the stream");
      restartVideoStream(camera, videoElement, 1000);
    },
    { once: true, signal: listeners.signal },
  );

  mediaSource.addEventListener("sourceopen", () => {
    if (videoElement._ws !== ws) return;
    // Backend transmuxer sends fMP4 (fragmented MP4), not raw H.264.
    // Support Baseline (avc1.42E01E), Main (avc1.4D401E), and High profiles.
    // High@L5.1 (avc1.640032) covers 2688x1512@30fps level 5.0 from Axis cameras.
    const mimeTypes = [
      'video/mp4; codecs="avc1.640032"', // High@L5.1 (covers level 5.0)
      'video/mp4; codecs="avc1.640028"', // High@L4.1
      'video/mp4; codecs="avc1.42E01E"', // Baseline@L3.1
      'video/mp4; codecs="avc1.4D401E"', // Main@L3.1
    ];

    let mimeType = null;
    for (const mt of mimeTypes) {
      if (MediaSource.isTypeSupported(mt)) {
        mimeType = mt;
        break;
      }
    }

    if (!mimeType) {
      console.error("No supported H.264 MIME type found");
      return;
    }

    console.log("Using MIME type:", mimeType, "for", cameraId);

    try {
      sourceBuffer = mediaSource.addSourceBuffer(mimeType);
      sourceBuffers.set(cameraId, sourceBuffer);
      sourceBuffer.mode = "segments";

      // Attempt to play once SourceBuffer is ready
      videoElement.play().catch((e) => {
        console.warn("Autoplay prevented for", cameraId, e);
      });

      sourceBuffer.addEventListener("error", (_e) => {
        console.error("SourceBuffer error for", cameraId, _e);
      });

      sourceBuffer.addEventListener("updateend", onUpdateEnd);
      // Pieces that arrived before sourceopen, such as the init segment.
      appendNext();
    } catch (_e) {
      console.error("Failed to create SourceBuffer:", _e);
    }
  });

  const ws = new WebSocket(wsUrl);
  ws.binaryType = "arraybuffer";

  // A note over the player until its first picture. A restart
  // keeps "No signal" up rather than going back to "Connecting…" every
  // few seconds while the camera sends nothing.
  if (videoElement._signal !== "none")
    showSignal(videoElement, camera, "connecting");
  // "No signal" unless the picture moves on in time. A camera that goes
  // silent closes nothing: Part 1 keeps the subscription open, so the
  // picture just freezes.
  const expectPicture = (ms) => {
    globalThis.clearTimeout(noSignalTimers.get(videoElement));
    const timer = globalThis.setTimeout(() => {
      if (videoElement._ws === ws) showSignal(videoElement, camera, "none");
    }, ms);
    // Node's timers keep the tests running; a browser's are numbers.
    timer?.unref?.();
    noSignalTimers.set(videoElement, timer);
  };
  expectPicture(FIRST_PICTURE_MS);
  // The first picture, and every step of the picture after it: live again
  // when a frozen picture moves on.
  const pictureMoved = () => {
    if (videoElement._ws !== ws) return;
    if (videoElement._signal !== "live")
      showSignal(videoElement, camera, "live");
    expectPicture(STALLED_MS);
  };
  for (const event of ["loadeddata", "timeupdate"])
    videoElement.addEventListener(event, pictureMoved, {
      signal: listeners.signal,
    });

  ws.addEventListener("open", () => {
    console.log("WebSocket connected for", cameraId);
  });

  ws.addEventListener("message", (event) => {
    // Backend sends fMP4 in arbitrary pieces; they must stay in order.
    queue.push(event.data);
    appendNext();
  });

  ws.addEventListener("close", (event) => {
    console.log("WebSocket closed for", cameraId);
    // Only this stream's own state; a restart may already own the camera.
    if (mediaSources.get(cameraId) === mediaSource) {
      cleanupVideoStream(cameraId);
    }
    if (videoElement._ws !== ws) return;
    if (event.code === 1008) {
      stopVideoStream(videoElement);
      showSignal(videoElement, camera, "none");
    } else restartVideoStream(camera, videoElement, VIDEO_RECONNECT_MS);
  });

  ws.addEventListener("error", (e) => {
    console.error("WebSocket error for", cameraId, e);
  });

  // Store WebSocket reference on video element for cleanup
  videoElement._ws = ws;
  // Only once ws exists: the listener reads it, and stopVideoStream,
  // which every later stop or restart calls, removes it again.
  document.addEventListener("visibilitychange", onVisibilityChange);
  videoElement._stopCatchUp = () =>
    document.removeEventListener("visibilitychange", onVisibilityChange);
}

// Both server disconnects and decoding errors restart from a fresh media
// source. Stopping or replacing the player cancels its scheduled restart.
function restartVideoStream(camera, videoElement, delay) {
  stopVideoStream(videoElement);
  const timer = globalThis.setTimeout(() => {
    if (reconnectTimers.get(videoElement) !== timer) return;
    reconnectTimers.delete(videoElement);
    if (videoElement.isConnected && !videoElement._ws) {
      startVideoStream(camera, videoElement);
    }
  }, delay);
  reconnectTimers.set(videoElement, timer);
  // A stream that ends before its first picture had no signal; one that
  // had pictures reconnects. Either way the picture is gone until the new
  // stream sends one. Shown once the retry is set, which the note tells.
  showSignal(
    videoElement,
    camera,
    videoElement._signal === "live" ? "connecting" : "none",
  );
}

export function cleanupVideoStream(cameraId) {
  const mediaSource = mediaSources.get(cameraId);
  const sourceBuffer = sourceBuffers.get(cameraId);

  if (sourceBuffer) {
    try {
      if (mediaSource && mediaSource.readyState === "open") {
        sourceBuffer.abort();
      }
    } catch {
      // Ignore
    }
    sourceBuffers.delete(cameraId);
  }

  if (mediaSource) {
    try {
      if (mediaSource.readyState === "open") {
        mediaSource.endOfStream();
      }
    } catch {
      // Ignore
    }
    mediaSources.delete(cameraId);
  }

  // Clear segment queue
  segmentQueues.delete(cameraId);
}

export function stopVideoStream(videoElement) {
  globalThis.clearTimeout(reconnectTimers.get(videoElement));
  reconnectTimers.delete(videoElement);
  videoElement._stopCatchUp?.();
  videoElement._stopCatchUp = null;
  globalThis.clearTimeout(noSignalTimers.get(videoElement));
  noSignalTimers.delete(videoElement);
  streamListeners.get(videoElement)?.abort();
  streamListeners.delete(videoElement);
  const ws = videoElement._ws;
  videoElement._ws = null;
  if (ws) ws.close();
  if (videoElement.src) {
    URL.revokeObjectURL(videoElement.src);
    videoElement.src = "";
  }
}

export const mediaSourcesMap = mediaSources;
export const sourceBuffersMap = sourceBuffers;

// The player as markup, as createVideoElement() sets it up. Muted, so the
// browser lets it play on its own. The note over it says why there is no
// picture until one comes.
function videoMarkup(camera) {
  return `<video id="video-${esc(camera.id)}" muted autoplay playsinline style="width: 100%; height: 100%; object-fit: cover"></video><div class="video-signal" role="status">${signalNote("connecting")}</div>`;
}

export function cameraCard(camera) {
  const expanded = camera.id === selectedId;
  const name = esc(camera.name);
  const locationName = esc(camera.location || "Location not specified");
  // The open camera's live player replaces this preview right after the
  // cards are drawn (applyStatusWithoutRebuilding), as /ws/video for any
  // streamable status (AD-19). There is no MediaMTX player page to show.
  const preview = snapshotMarkup(camera);

  const health = cameraHealth(camera);
  const panel =
    expanded && camera.camera_id
      ? `<div class="health-slot">${healthPanel(health, selectedPeriods)}</div>`
      : "";

  // Beside the open camera's video: its anomalies as they are detected
  // (T3-28).
  const liveAnomalies = expanded
    ? `<aside class="live-anomalies" aria-label="Live anomalies"><div class="live-anomalies-head"><b>Live anomalies</b><span class="live-event-log">${liveEventLogLink(feed.state)}</span></div><div class="live-anomaly-slot" aria-live="polite">${liveAnomaliesHtml(feed.state)}</div></aside>`
    : "";
  // Above the open camera's video, at its right edge: its status, its
  // zoom and focus (T1-21), and the way to its zones and lines.
  const optics = camera.camera_id
    ? `<button type="button" class="control" data-optics-toggle="${esc(camera.camera_id)}" aria-expanded="${isOpticsOpen(camera.camera_id)}" aria-controls="opticsPanel">Zoom and focus</button>`
    : "";
  // Shown once the camera's zones and lines have loaded and it has any.
  const placesToggle = camera.camera_id
    ? `<button type="button" class="control" data-places-toggle aria-pressed="false" hidden>Show zones and lines</button>`
    : "";
  const actions = expanded
    ? `<div class="cam-actions"><span class="badge"${hideBadge(playerLabel(camera)) ? " hidden" : ""}>${playerLabel(camera)}</span>${placesToggle}${optics}<button type="button" class="control" data-zones="${esc(camera.id)}">Zones &amp; lines →</button>${opticsPanelMarkup(camera.camera_id)}</div>`
    : "";

  const title = `<button type="button" class="cc-body" aria-expanded="${expanded}">
      <span><b>${name}</b><em>${locationName}</em></span>
      <span class="health-flag-slot">${healthFlag(health)}</span>
      <span class="badge"${hideBadge(playerLabel(camera)) ? " hidden" : ""}>${playerLabel(camera)}</span>
    </button>`;
  // The open camera's name and its actions share one row that wraps, so a
  // long name pushes the actions to a row of their own instead of running
  // under them.
  const head = expanded
    ? `<div class="cam-head">${title}${actions}</div>`
    : title;

  return `<article class="camcard ${expanded ? "expanded" : ""}" data-cam="${esc(camera.id)}">
    <div class="thumb">${preview}</div>
    ${liveAnomalies}
    ${head}
    ${panel}
  </article>`;
}

// Closes the live video of every player in the grid. Removing a <video>
// from the page does not close its WebSocket, and Part 3 keeps an ffmpeg
// and a Part 1 subscription running for every open one.
function stopLiveVideo() {
  for (const video of grid.querySelectorAll("video")) stopVideoStream(video);
}

// Puts the open camera's zones and lines over its video again, after the
// card was built anew or they have loaded.
function mountPlaces() {
  removePlaces();
  removePlaces = () => {};
  const camera = selectedCamera();
  const card = grid?.querySelector?.(".camcard.expanded");
  if (!camera || !card || places.cameraId !== camera.camera_id) return;
  if (!places.shapes) return;
  removePlaces = mountLivePlaces({
    card,
    shapes: places.shapes,
    visible: places.visible,
    onToggle: (visible) => {
      places.visible = visible;
    },
  });
}

// Loads the open camera's zones and lines. A camera without them, or
// whose lists cannot be loaded, has no toggle.
async function loadPlaces() {
  const camera = selectedCamera();
  const cameraId = camera?.camera_id ?? null;
  places = { cameraId, shapes: null, visible: false };
  if (!cameraId) return;
  const list = async (kind) => {
    try {
      const items = await getJson(
        `/cameras/${encodeURIComponent(cameraId)}/${kind}`,
      );
      return Array.isArray(items) ? items : [];
    } catch (error) {
      console.warn(`Could not load the camera's ${kind}`, error);
      return [];
    }
  };
  const [zones, lines] = await Promise.all([list("zones"), list("lines")]);
  // Another camera may have been opened meanwhile.
  if (places.cameraId !== cameraId || selectedCamera()?.camera_id !== cameraId)
    return;
  places.shapes = livePlaceShapes(zones, lines);
  mountPlaces();
}

function renderCameras() {
  rendered = true;
  feed.show(selectedCamera()?.camera_id ?? null);
  grid.classList.toggle("has-expanded", selectedId !== null);
  back.hidden = selectedId === null;
  stopLiveVideo();
  grid.innerHTML = cameras.length
    ? cameras.map(cameraCard).join("")
    : "<p>No cameras registered.</p>";
  // Starts the open camera's live video, however it was opened: by a
  // click, from a link or the header, or coming back from its zones.
  applyStatusWithoutRebuilding();
  mountPlaces();
}

// Shown in place of the cards while the first camera list loads, and
// when it could not be loaded. "No cameras registered." is only
// for a list that loaded and is empty. The error is the box with Retry
// the other views use, one element, so the grid gives it the full width.
const LOADING_CAMERAS = "<p>Loading cameras...</p>";
const CAMERAS_FAILED =
  '<div class="empty error"><p role="alert">Could not load cameras.</p><button type="button" class="control" data-cameras-retry>Retry</button></div>';

function selectCamera(id) {
  if (id !== selectedId) closeOptics();
  selectedId = id;
  selectedPeriods = undefined;
  // Coming back from its zones and lines loads them again, as they may
  // have changed there.
  places = { cameraId: null, shapes: null, visible: false };
  renderCameras();
  if (id !== null) {
    loadSelectedPeriods();
    void loadPlaces();
  }
}

function selectedCamera() {
  return cameras.find((c) => c.id === selectedId) ?? null;
}

const loadPeriods = periodsLoader(
  (cameraId) =>
    getJson(`/camera-health/periods?camera_id=${encodeURIComponent(cameraId)}`),
  (id, periods) => {
    if (id !== selectedId) return;
    selectedPeriods = periods;
    applyHealth();
  },
);

function loadSelectedPeriods() {
  const camera = selectedCamera();
  if (camera?.camera_id) loadPeriods(camera.id, camera.camera_id);
}

// Updates the triangles and the open camera's panel without rebuilding
// the cards, so a playing livestream is not reloaded.
function applyHealth() {
  if (!grid) return;
  for (const card of grid.querySelectorAll(".camcard")) {
    const camera = cameras.find((c) => c.id === card.dataset.cam);
    if (!camera) continue;
    const health = cameraHealth(camera);
    const flag = card.querySelector(".health-flag-slot");
    if (flag) replaceIfChanged(flag, healthFlag(health));
    const slot = card.querySelector(".health-slot");
    if (slot) replaceIfChanged(slot, healthPanel(health, selectedPeriods));
  }
}

// Shows the camera with this dashboard id enlarged, as when coming back
// from its zones and lines.
export function openCamera(id) {
  if (cameras.some((c) => c.id === id)) selectCamera(id);
  else pendingId = id;
}

// Shows the camera with this UUID enlarged, as from the header's lists.
export function openCameraByCameraId(cameraId) {
  const camera = cameras.find((c) => c.camera_id === cameraId);
  if (camera) chooseCamera(camera.id);
  else pendingCameraId = cameraId;
}

// An anomaly pushed over the WebSocket, shown if it is the open camera's.
export function addCameraAnomaly(anomaly) {
  feed.push(anomaly);
}

// After a WebSocket reconnect, since pushes were missed meanwhile.
export function reloadCameraAnomalies() {
  return feed.reload();
}

export function resetCameraView() {
  if (view.hidden) {
    // Zoom and focus stop reading the camera every second.
    closeOptics();
    if (selectedId !== null) {
      selectedId = null;
      feed.show(null);
      removePlaces();
      removePlaces = () => {};
      places = { cameraId: null, shapes: null, visible: false };
      stopLiveVideo();
      grid.replaceChildren();
      rendered = false;
    }
    return;
  }
  if (selectedId !== null) selectCamera(null);
  if (!rendered) {
    // The grid is empty: not shown yet, or cleared when the view was left.
    grid.innerHTML = LOADING_CAMERAS;
    loadCameras();
  }
}

function applyStatusWithoutRebuilding() {
  for (const camera of cameras) {
    const card = [...grid.querySelectorAll(".camcard")].find(
      (el) => el.dataset.cam === camera.id,
    );
    if (!card) continue;

    const thumb = card.querySelector(".thumb");
    // The player tells the status where it is unknown.
    const signal = thumb?.querySelector("video")?._signal;
    setBadges(card, playerLabel(camera, signal));

    if (!thumb) continue;
    const playing = thumb.querySelector("video");

    updateCameraPreview(
      thumb,
      camera,
      camera.id === selectedId,
      snapshotMarkup,
      (current) => {
        if (!isStreamable(current)) return snapshotMarkup(current);
        // Start on the element in the page, not on this detached one.
        setTimeout(() => {
          const shown = document.getElementById(`video-${current.id}`);
          if (shown) startVideoStream(current, shown);
        }, 0);
        return videoMarkup(current);
      },
    );
    // A replaced player must close its WebSocket, or Part 3 keeps an
    // ffmpeg and a Part 1 subscription running for it.
    if (playing && !thumb.contains(playing)) stopVideoStream(playing);
  }
}

async function loadCameras() {
  if (refreshing) return;
  refreshing = true;
  try {
    const records = await getJson("/cameras");
    if (view.hidden || document.hidden) return;
    if (!Array.isArray(records)) throw new Error("Invalid camera response");
    const incoming = records.map((camera) => ({
      ...camera,
      id: String(camera.id),
      stream_path: camera.stream_path || String(camera.id),
      status: camera.status || "unknown",
    }));
    const oldIds = cameras.map((c) => c.id).join("|");
    cameras = incoming;
    if (selectedId && !cameras.some((c) => c.id === selectedId))
      selectedId = null;
    if (pendingCameraId || pendingId) {
      const pending = cameras.find(
        (c) =>
          (pendingCameraId && c.camera_id === pendingCameraId) ||
          (pendingId && c.id === pendingId),
      );
      const fromHeader = pendingCameraId !== null;
      pendingCameraId = null;
      pendingId = null;
      if (pending) selectedId = pending.id;
      if (pending && fromHeader) onChoose(pending.id, false);
      else if (!pending && !fromHeader) onChoose(null, true);
      selectedPeriods = undefined;
      places = { cameraId: null, shapes: null, visible: false };
      renderCameras();
      loadSelectedPeriods();
      if (selectedId !== null) void loadPlaces();
    } else if (!rendered || oldIds !== cameras.map((c) => c.id).join("|"))
      renderCameras();
    else applyStatusWithoutRebuilding();
  } catch (error) {
    if (view.hidden || document.hidden) return;
    console.warn("Could not update camera statuses", error);
    // Avoid claiming a previously online camera is still online when status service fails.
    cameras = cameras.map((camera) => ({ ...camera, status: "unknown" }));
    // With no list loaded yet there is nothing to show: say so, and stay
    // unrendered so the next success, by Retry or the poll, shows the
    // cards.
    if (!rendered && !cameras.length) grid.innerHTML = CAMERAS_FAILED;
    else if (!rendered) renderCameras();
    else applyStatusWithoutRebuilding();
  } finally {
    refreshing = false;
  }
}

function refreshSnapshots() {
  grid.querySelectorAll(".camcard").forEach((card) => {
    if (selectedId !== null && card.dataset.cam !== selectedId) return;
    const camera = cameras.find((c) => c.id === card.dataset.cam);
    if (!camera?.snapshot_url) return;
    // No requests for cards outside the viewport.
    const box = card.getBoundingClientRect();
    if (box.bottom < 0 || box.top > globalThis.innerHeight) return;
    refreshSnapshotImage(card.querySelector(".thumb img"), camera.snapshot_url);
  });
}

// Marks a period seen for everyone and reloads the health (T1-19).
async function markPeriodSeen(periodId) {
  try {
    await markHealthPeriodSeen(periodId);
  } catch (err) {
    console.warn("Could not mark the period seen", err);
  }
  await refreshHealth();
}

// openAnomaly(anomalyId) opens an anomaly selected in the live list.
// choose(id, replace) is called when the user opens a camera or goes back
// to all cameras (null). openEventLog(cameraId) opens the Event log
// filtered to the open camera, by its UUID.
export function initCameras(
  openZones = () => {},
  openAnomaly = () => {},
  choose = () => {},
  openEventLog = () => {},
) {
  onOpenZones = openZones;
  onChoose = choose;
  onOpenEventLog = openEventLog;
  grid = document.getElementById("camGrid");
  back = document.getElementById("camBack");
  view = document.getElementById("camerasView");
  grid.addEventListener("error", handleSnapshotError, true);
  grid.addEventListener("load", handleSnapshotLoad, true);
  // An anomaly in the open camera's live list opens its details.
  onAnomalySelect(grid, openAnomaly);
  // Zoom and focus of the open camera (T1-21); "Check zones & lines"
  // opens its zones.
  initCameraOptics(grid, () => {
    const camera = selectedCamera();
    closeOptics();
    if (camera) onOpenZones(camera.id);
  });

  grid.addEventListener("click", (event) => {
    // Retry after the camera list could not be loaded. The button
    // stays disabled until the answer replaces it.
    const retry = event.target.closest("button[data-cameras-retry]");
    if (retry) {
      retry.disabled = true;
      void loadCameras();
      return;
    }
    // A period in the open camera's image health log (T1-19).
    const periodId = event.target.closest("button[data-period]")?.dataset
      ?.period;
    if (periodId) {
      markPeriodSeen(periodId);
      return;
    }
    const zones = event.target.closest("button[data-zones]");
    if (zones) {
      closeOptics();
      onOpenZones(zones.dataset.zones);
      return;
    }
    // The open camera's zoom and focus controls (T1-21).
    const toggle = event.target.closest("button[data-optics-toggle]");
    if (toggle?.dataset?.opticsToggle) {
      const cameraId = toggle.dataset.opticsToggle;
      const open = !isOpticsOpen(cameraId);
      if (open) openOptics(cameraId, toggle.closest(".cam-actions"));
      else closeOptics();
      toggle.setAttribute("aria-expanded", String(open));
      return;
    }
    if (event.target.closest(".optics-panel")?.classList) return;
    // "See all in Event log" under the open camera's live anomalies.
    if (event.target.closest("button[data-camera-event-log]")) {
      const cameraId = selectedCamera()?.camera_id;
      if (cameraId) onOpenEventLog(cameraId);
      return;
    }
    if (event.target.closest(".live-anomalies")) return;
    // Anywhere on a card in the grid opens that camera.
    const card = event.target.closest(".camcard");
    if (card && card.dataset.cam !== selectedId) chooseCamera(card.dataset.cam);
  });

  back
    .querySelector("button")
    .addEventListener("click", () => chooseCamera(null));
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || view.hidden || selectedId === null) return;
    // Escape in an anomaly's details, opened from the live list, closes
    // only the details (js/anomaly-detail.js), not the camera.
    if (document.getElementById("detailPanel")?.hidden === false) return;
    // Escape in the zoom confirmation or a Zoom or Focus value cancels
    // only that (js/camera-optics.js).
    if (opticsHandlesEscape(event)) return;
    chooseCamera(null);
  });
  // Health is polled for the header in every view; the open camera's log
  // is reloaded with it.
  onHealthChange((kind) => {
    applyHealth();
    // A period opened or closed changes the notifications too.
    if (kind === "notifications" && selectedId !== null && !view.hidden)
      loadSelectedPeriods();
  });
  globalThis.setInterval(async () => {
    if (view.hidden || document.hidden) return;
    await loadCameras();
    if (!view.hidden && !document.hidden) refreshSnapshots();
  }, SNAPSHOT_REFRESH_MS);
}
