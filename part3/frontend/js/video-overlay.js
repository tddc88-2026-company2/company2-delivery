// Markings in the video of an anomaly or a regular event (T3-34): a box
// that follows each object of the event, or the outline of the event's
// zone, drawn on a layer over the video. The camera's zones and lines
// can be shown too, faintly and only on request. The data comes from
// GET /anomalies/{id}/overlay or GET /events/{id}/overlay.
// The functions down to mountOverlay need no DOM.
import { objectLabel } from "./format.js";
import { browserStorage } from "./theme.js";

export const OVERLAY_KEY = "video-markings";
// A track is drawn only while a stored box is this close in time to what
// the video shows (U3-34-09): the longest gap Part 1 leaves between the
// boxes of an object it still sees, so a longer silence means the object
// was not seen. The backend sends it as max_box_age_ms, derived from
// Part 1's POSITION_SAMPLE_HZ; this is only the fallback when it does not.
export const DEFAULT_MAX_BOX_AGE_MS = 1000;
// One colour per track (U3-34-05), picked to stand out on video in both
// daylight and night images. A fifth track starts over.
export const TRACK_COLORS = ["#ffd60a", "#3ddcff", "#ff6bd6", "#8dff6b"];
// The zone's colour is one no track uses, so a zone is never mistaken for
// an object's box.
export const ZONE_COLOR = "#b794ff";
// The camera's zones and lines are drawn faintly, so they show where they
// are without hiding the picture or the markings. The zone the event is
// about stands out in the zone colour, and its line in a colour of its
// own, which no track or zone uses.
export const PLACE_FILL = "rgb(255 255 255 / 10%)";
export const PLACE_LINE = "rgb(255 255 255 / 45%)";
export const INVOLVED_FILL = "rgb(183 148 255 / 16%)";
export const INVOLVED_LINE = ZONE_COLOR;
export const INVOLVED_CROSSING = "#ff6a3d";
const SHADOW = "rgb(0 0 0 / 55%)";

// The stored choice: shown unless the user turned the markings off, also
// when the storage cannot be read (U3-34-07).
export function readOverlayVisible(storage) {
  try {
    return storage?.getItem(OVERLAY_KEY) !== "off";
  } catch {
    return true;
  }
}

// Stores the choice. A storage that cannot be written only means it is
// not remembered.
export function saveOverlayVisible(storage, visible) {
  try {
    if (visible) storage?.removeItem(OVERLAY_KEY);
    else storage?.setItem(OVERLAY_KEY, "off");
  } catch {
    // Not remembered; the page still uses the choice until it is reloaded.
  }
}

// The tracks that have stored boxes: the only ones that can be drawn.
export function drawableTracks(overlay) {
  return (overlay?.tracks ?? []).filter(
    (track) => Array.isArray(track.boxes) && track.boxes.length > 0,
  );
}

// The zone outline is drawn only when no object can be marked (U3-34-06).
export function zoneToDraw(overlay) {
  if (drawableTracks(overlay).length > 0) return null;
  const polygon = overlay?.zone?.polygon;
  return Array.isArray(polygon) && polygon.length >= 3 ? overlay.zone : null;
}

// The lines the event is about, such as the crossed line of a
// line_crossed event. Like the event's zone they are part of the
// markings, so they show by default, also when objects are marked.
export function involvedLines(overlay) {
  return placeShapes(overlay).filter(
    (shape) => shape.kind === "line" && shape.involved,
  );
}

// False when there is nothing to mark, so the control is hidden (U3-34-08).
export function hasMarkings(overlay) {
  return (
    drawableTracks(overlay).length > 0 ||
    zoneToDraw(overlay) !== null ||
    involvedLines(overlay).length > 0
  );
}

// The camera's zones and lines that can be drawn: a zone needs three
// points and a line two. Lines come after zones and the event's own ones
// last, so the event's line is drawn on top of everything.
export function placeShapes(overlay) {
  const shapes = [];
  for (const zone of overlay?.zones ?? []) {
    if (Array.isArray(zone?.polygon) && zone.polygon.length >= 3) {
      shapes.push({
        kind: "area",
        name: zone.name,
        involved: zone.involved === true,
        points: zone.polygon,
      });
    }
  }
  for (const line of overlay?.lines ?? []) {
    if (Array.isArray(line?.points) && line.points.length >= 2) {
      shapes.push({
        kind: "line",
        name: line.name,
        involved: line.involved === true,
        points: line.points.slice(0, 2),
      });
    }
  }
  const rank = (shape) =>
    (shape.involved ? 2 : 0) + (shape.kind === "line" ? 1 : 0);
  return shapes
    .map((shape, index) => ({ shape, index }))
    .sort((a, b) => rank(a.shape) - rank(b.shape) || a.index - b.index)
    .map(({ shape }) => shape);
}

// False when the camera has no zones or lines, so their control is
// hidden.
export function hasPlaces(overlay) {
  return placeShapes(overlay).length > 0;
}

// The box of a track at timeMs into the clip as {left, top, right,
// bottom}, or null when no stored box is close enough in time. Between
// two stored boxes the edges are interpolated, so the box moves smoothly
// although only a few per second are stored (U3-34-03).
export function boxAt(boxes, timeMs, maxAgeMs = DEFAULT_MAX_BOX_AGE_MS) {
  if (!Array.isArray(boxes) || boxes.length === 0) return null;
  // Binary search for the first box after timeMs.
  let low = 0;
  let high = boxes.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (boxes[middle][0] <= timeMs) low = middle + 1;
    else high = middle;
  }
  const before = boxes[low - 1];
  const after = boxes[low];
  const edges = (box) => ({
    left: box[1],
    top: box[2],
    right: box[3],
    bottom: box[4],
  });
  const near = (box) => box && Math.abs(box[0] - timeMs) <= maxAgeMs;

  if (before && after && after[0] - before[0] <= 2 * maxAgeMs) {
    const share = (timeMs - before[0]) / (after[0] - before[0] || 1);
    const mix = (index) =>
      before[index] + (after[index] - before[index]) * share;
    return { left: mix(1), top: mix(2), right: mix(3), bottom: mix(4) };
  }
  // A gap in the track, or its first or last box: hold the nearest one
  // for a moment rather than slide the box across the gap.
  if (near(before) && near(after)) {
    return edges(timeMs - before[0] <= after[0] - timeMs ? before : after);
  }
  if (near(before)) return edges(before);
  if (near(after)) return edges(after);
  return null;
}

// Where the picture is inside the video element. The element keeps the
// picture's proportions (object-fit: contain), so a panel of another
// shape leaves bars on two sides, and the boxes must skip them.
export function pictureRect(videoWidth, videoHeight, boxWidth, boxHeight) {
  if (!(videoWidth > 0 && videoHeight > 0 && boxWidth > 0 && boxHeight > 0)) {
    return { x: 0, y: 0, width: boxWidth || 0, height: boxHeight || 0 };
  }
  const scale = Math.min(boxWidth / videoWidth, boxHeight / videoHeight);
  const width = videoWidth * scale;
  const height = videoHeight * scale;
  return {
    x: (boxWidth - width) / 2,
    y: (boxHeight - height) / 2,
    width,
    height,
  };
}

const capitalised = (text) => text.charAt(0).toUpperCase() + text.slice(1);

// What a track is called in the legend: its role in the event when it has
// a telling one, and its class, such as "Giver (Human)".
export function trackLabel(track, index) {
  const type = track.object_type ? objectLabel(track.object_type) : null;
  const role =
    track.role && track.role !== "subject" ? capitalised(track.role) : null;
  if (role && type) return `${role} (${type})`;
  return role ?? type ?? `Object ${index + 1}`;
}

// The legend's rows: one per drawable track, or one for the zone, and
// one for each line the event is about.
export function legendItems(overlay) {
  const lines = involvedLines(overlay).map((line) => ({
    color: INVOLVED_CROSSING,
    label: line.name ? `Line: ${line.name}` : "Line",
  }));
  const zone = zoneToDraw(overlay);
  if (zone)
    return [{ color: ZONE_COLOR, label: `Zone: ${zone.name}` }, ...lines];
  return [
    ...drawableTracks(overlay).map((track, index) => ({
      color: TRACK_COLORS[index % TRACK_COLORS.length],
      label: trackLabel(track, index),
    })),
    ...lines,
  ];
}

// How close in time a stored box must be to be drawn: the backend's
// max_box_age_ms, or the fallback when it sends none or a bad value.
export function maxBoxAge(overlay) {
  const value = overlay?.max_box_age_ms;
  return Number.isFinite(value) && value > 0 ? value : DEFAULT_MAX_BOX_AGE_MS;
}

// The shapes to draw at timeMs, in normalised image coordinates: a box
// per track that is in the picture then, or the zone's outline. Only the
// tracks of the overlay are drawn, which are the event's own (U3-34-04).
export function shapesAt(overlay, timeMs) {
  const zone = zoneToDraw(overlay);
  if (zone) {
    return [{ kind: "zone", color: ZONE_COLOR, points: zone.polygon }];
  }
  const shapes = [];
  const maxAgeMs = maxBoxAge(overlay);
  drawableTracks(overlay).forEach((track, index) => {
    const box = boxAt(track.boxes, timeMs, maxAgeMs);
    if (!box) return;
    shapes.push({
      kind: "box",
      color: TRACK_COLORS[index % TRACK_COLORS.length],
      ...box,
    });
  });
  return shapes;
}

// Draws the camera's zones and lines on a 2D canvas context, inside
// rect, each with its name: faintly, the event's own zone stronger in the
// zone colour, and the event's own line in its own colour with a dot at
// its start and end.
export function drawPlaces(context, shapes, rect) {
  const x = (value) => rect.x + value * rect.width;
  const y = (value) => rect.y + value * rect.height;
  const trace = (shape) => {
    context.beginPath();
    shape.points.forEach((point, index) => {
      if (index === 0) context.moveTo(x(point.x), y(point.y));
      else context.lineTo(x(point.x), y(point.y));
    });
  };
  for (const shape of shapes) {
    const crossing = shape.involved && shape.kind === "line";
    let color = PLACE_LINE;
    if (crossing) color = INVOLVED_CROSSING;
    else if (shape.involved) color = INVOLVED_LINE;
    context.lineJoin = "round";
    context.lineCap = "round";
    context.setLineDash?.(
      shape.kind === "line" && !shape.involved ? [6, 4] : [],
    );
    if (crossing) {
      // A dark line under it keeps it readable on any image.
      context.lineWidth = 6;
      context.strokeStyle = SHADOW;
      trace(shape);
      context.stroke();
    }
    let width = 1.5;
    if (crossing) width = 3;
    else if (shape.involved) width = 2.5;
    context.lineWidth = width;
    context.strokeStyle = color;
    trace(shape);
    if (shape.kind === "area") {
      context.closePath();
      context.fillStyle = shape.involved ? INVOLVED_FILL : PLACE_FILL;
      context.fill();
    }
    context.stroke();
    context.setLineDash?.([]);
    if (crossing && typeof context.arc === "function") {
      for (const point of shape.points) {
        context.beginPath();
        context.arc(x(point.x), y(point.y), 5, 0, 2 * Math.PI);
        context.fillStyle = color;
        context.fill();
        context.lineWidth = 2;
        context.strokeStyle = SHADOW;
        context.stroke();
      }
    }
    if (shape.name && typeof context.fillText === "function") {
      context.font = shape.involved
        ? "600 12px system-ui, sans-serif"
        : "12px system-ui, sans-serif";
      context.fillStyle = color;
      // A zone's name by its first point, a line's by its middle, so
      // they do not cover each other where a line starts on a zone's
      // corner.
      const [first, second] = shape.points;
      const at =
        shape.kind === "line"
          ? { x: (first.x + second.x) / 2, y: (first.y + second.y) / 2 }
          : first;
      context.fillText(shape.name, x(at.x) + 6, y(at.y) + 14);
    }
  }
}

// Draws the shapes on a 2D canvas context, inside rect.
export function drawShapes(context, shapes, rect) {
  const x = (value) => rect.x + value * rect.width;
  const y = (value) => rect.y + value * rect.height;
  for (const shape of shapes) {
    context.lineJoin = "round";
    // A dark line under the coloured one keeps it readable on any image.
    for (const [width, color] of [
      [5, "rgb(0 0 0 / 55%)"],
      [2.5, shape.color],
    ]) {
      context.lineWidth = width;
      context.strokeStyle = color;
      context.beginPath();
      if (shape.kind === "zone") {
        shape.points.forEach((point, index) => {
          if (index === 0) context.moveTo(x(point.x), y(point.y));
          else context.lineTo(x(point.x), y(point.y));
        });
        context.closePath();
      } else {
        context.rect(
          x(shape.left),
          y(shape.top),
          (shape.right - shape.left) * rect.width,
          (shape.bottom - shape.top) * rect.height,
        );
      }
      context.stroke();
    }
  }
}

function legendHtml(items, doc) {
  const list = doc.createDocumentFragment();
  for (const item of items) {
    const row = doc.createElement("li");
    const swatch = doc.createElement("span");
    swatch.className = "video-marking-swatch";
    swatch.style.background = item.color;
    swatch.setAttribute("aria-hidden", "true");
    row.append(swatch, item.label);
    list.append(row);
  }
  return list;
}

// Puts the layer over the video and shows the controls and the legend.
// The markings have one control and the camera's zones and lines another,
// each shown only when there is something for it; the zones and lines
// start hidden, except the event's own line, which is a marking. Returns
// a function that removes it all again. Does nothing, and returns a
// no-op, when there is nothing to draw or the page lacks the elements.
export function mountOverlay({
  area,
  video,
  bar,
  toggle,
  placesToggle,
  legend,
  overlay,
  storage = browserStorage(),
  doc = globalThis.document,
  view = globalThis,
}) {
  const markings = hasMarkings(overlay);
  const places = placesToggle ? placeShapes(overlay) : [];
  const ownLines = involvedLines(overlay);
  const ready =
    (markings || places.length > 0) &&
    area &&
    bar &&
    toggle &&
    legend &&
    typeof video?.addEventListener === "function" &&
    typeof doc?.createElement === "function";
  if (!ready) return () => {};

  const canvas = doc.createElement("canvas");
  canvas.className = "video-markings";
  canvas.setAttribute("aria-hidden", "true");
  area.append(canvas);
  const context = canvas.getContext?.("2d");
  let visible = markings && readOverlayVisible(storage);
  let placesVisible = false;
  let frameRequest = null;
  let removed = false;

  const draw = () => {
    if (removed || !context) return;
    const ratio = view.devicePixelRatio || 1;
    const width = canvas.clientWidth;
    const height = canvas.clientHeight;
    if (canvas.width !== Math.round(width * ratio)) {
      canvas.width = Math.round(width * ratio);
    }
    if (canvas.height !== Math.round(height * ratio)) {
      canvas.height = Math.round(height * ratio);
    }
    context.setTransform(ratio, 0, 0, ratio, 0, 0);
    context.clearRect(0, 0, width, height);
    const rect = pictureRect(
      video.videoWidth,
      video.videoHeight,
      width,
      height,
    );
    if (placesVisible) drawPlaces(context, places, rect);
    // The event's own line is a marking; with the zones and lines shown
    // it is drawn among them already.
    else if (visible) drawPlaces(context, ownLines, rect);
    if (visible) {
      drawShapes(context, shapesAt(overlay, video.currentTime * 1000), rect);
    }
  };

  // While the video plays the layer is redrawn for every frame the
  // browser shows; paused, only when the time or the size changes.
  const cancelFrame = () => {
    if (frameRequest === null) return;
    if (typeof video.cancelVideoFrameCallback === "function") {
      video.cancelVideoFrameCallback(frameRequest);
    } else view.cancelAnimationFrame?.(frameRequest);
    frameRequest = null;
  };
  const nextFrame = () => {
    if (removed || frameRequest !== null) return;
    const step = () => {
      frameRequest = null;
      draw();
      if (!video.paused && !video.ended) nextFrame();
    };
    if (typeof video.requestVideoFrameCallback === "function") {
      frameRequest = video.requestVideoFrameCallback(step);
    } else if (typeof view.requestAnimationFrame === "function") {
      frameRequest = view.requestAnimationFrame(step);
    }
  };
  const redraw = () => {
    draw();
    nextFrame();
  };

  const showState = () => {
    toggle.hidden = !markings;
    toggle.setAttribute("aria-pressed", String(visible));
    toggle.textContent = visible ? "Hide markings" : "Show markings";
    legend.hidden = !visible;
    if (placesToggle) {
      placesToggle.hidden = places.length === 0;
      placesToggle.setAttribute("aria-pressed", String(placesVisible));
      placesToggle.textContent = placesVisible
        ? "Hide zones and lines"
        : "Show zones and lines";
    }
    canvas.hidden = !visible && !placesVisible;
  };
  const onToggle = () => {
    visible = !visible;
    saveOverlayVisible(storage, visible);
    showState();
    draw();
  };
  // Not remembered: the zones and lines start hidden on every video.
  const onPlacesToggle = () => {
    placesVisible = !placesVisible;
    showState();
    draw();
  };

  const videoEvents = ["play", "seeked", "timeupdate", "loadedmetadata"];
  videoEvents.forEach((type) => video.addEventListener(type, redraw));
  toggle.addEventListener("click", onToggle);
  placesToggle?.addEventListener("click", onPlacesToggle);
  view.addEventListener?.("resize", draw);

  legend.replaceChildren(legendHtml(legendItems(overlay), doc));
  bar.hidden = false;
  showState();
  redraw();

  return () => {
    removed = true;
    cancelFrame();
    videoEvents.forEach((type) => video.removeEventListener(type, redraw));
    toggle.removeEventListener("click", onToggle);
    placesToggle?.removeEventListener("click", onPlacesToggle);
    view.removeEventListener?.("resize", draw);
    canvas.remove();
    legend.replaceChildren();
    bar.hidden = true;
  };
}
