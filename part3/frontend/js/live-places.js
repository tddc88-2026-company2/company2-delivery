// The camera's zones and lines over its live video in the Cameras view,
// drawn as in an anomaly's video (T3-34): faint grey, transparent
// shapes with their names. A toggle above the video shows them; they
// start hidden.
// The functions down to mountLivePlaces need no DOM.
import { drawPlaces, pictureRect, placeShapes } from "./video-overlay.js";

// Where the picture is inside an element that fills it and cuts off what
// does not fit (object-fit: cover), as the live video and the snapshot
// are shown: the picture can be larger than the element.
export function coverRect(pictureWidth, pictureHeight, boxWidth, boxHeight) {
  if (!(
    pictureWidth > 0 &&
    pictureHeight > 0 &&
    boxWidth > 0 &&
    boxHeight > 0
  )) {
    return { x: 0, y: 0, width: boxWidth || 0, height: boxHeight || 0 };
  }
  const scale = Math.max(boxWidth / pictureWidth, boxHeight / pictureHeight);
  const width = pictureWidth * scale;
  const height = pictureHeight * scale;
  return {
    x: (boxWidth - width) / 2,
    y: (boxHeight - height) / 2,
    width,
    height,
  };
}

// The camera's zones and lines as shapes to draw, all faint: in the live
// video no event is about one of them.
export function livePlaceShapes(zones, lines) {
  const faint = (items) =>
    (Array.isArray(items) ? items : []).map((item) => ({
      ...item,
      involved: false,
    }));
  return placeShapes({ zones: faint(zones), lines: faint(lines) });
}

// The picture's size, from the video or the snapshot image, or null
// before it is known.
export function pictureSize(media) {
  const width = media?.videoWidth || media?.naturalWidth;
  const height = media?.videoHeight || media?.naturalHeight;
  return width > 0 && height > 0 ? { width, height } : null;
}

// Where to draw on a layer of the given size over media, which is shown
// with objectFit ("cover" or "contain"). An unknown picture size fills
// the layer.
export function placesRect(media, objectFit, width, height) {
  const size = pictureSize(media);
  if (!size) return { x: 0, y: 0, width, height };
  return objectFit === "contain"
    ? pictureRect(size.width, size.height, width, height)
    : coverRect(size.width, size.height, width, height);
}

export function toggleText(visible) {
  return visible ? "Hide zones and lines" : "Show zones and lines";
}

// Puts the layer over the open camera's video in card and makes its
// toggle show and hide it. The toggle is hidden when there is nothing to
// draw, and the layer is drawn only over a video or snapshot whose size
// is known, or over MediaMTX's player, whose size cannot be read.
// onToggle(visible) is told each change, so the choice survives the card
// being rebuilt. Returns a function that removes it all again.
export function mountLivePlaces({
  card,
  shapes,
  visible = false,
  onToggle = () => {},
  doc = globalThis.document,
  view = globalThis,
}) {
  const toggle = card?.querySelector?.("button[data-places-toggle]");
  const thumb = card?.querySelector?.(".thumb");
  if (!toggle || !thumb || typeof doc?.createElement !== "function")
    return () => {};
  if (!Array.isArray(shapes) || shapes.length === 0) {
    toggle.hidden = true;
    return () => {};
  }

  const canvas = doc.createElement("canvas");
  canvas.className = "live-places";
  canvas.setAttribute("aria-hidden", "true");
  card.append(canvas);
  const context = canvas.getContext?.("2d");
  let shown = visible;
  let removed = false;

  const draw = () => {
    if (removed || !context) return;
    // Drawn only over a picture: not over the placeholder of a camera
    // without one or a snapshot that failed, nor before a video or
    // snapshot has its size. MediaMTX's player is an iframe from
    // another origin, whose picture size cannot be read; it fills
    // its 16:9 box, and so does the layer.
    const media = thumb.querySelector("video, img:not([hidden]), iframe");
    const player = media?.tagName === "IFRAME";
    canvas.hidden = !shown || (!player && !pictureSize(media));
    if (canvas.hidden) return;
    const ratio = view.devicePixelRatio || 1;
    const width = thumb.clientWidth;
    const height = thumb.clientHeight;
    canvas.width = Math.round(width * ratio);
    canvas.height = Math.round(height * ratio);
    context.setTransform(ratio, 0, 0, ratio, 0, 0);
    context.clearRect(0, 0, width, height);
    const fit = view.getComputedStyle?.(media)?.objectFit;
    drawPlaces(context, shapes, placesRect(media, fit, width, height));
  };
  const showState = () => {
    toggle.hidden = false;
    toggle.setAttribute("aria-pressed", String(shown));
    toggle.textContent = toggleText(shown);
  };
  const onClick = () => {
    shown = !shown;
    onToggle(shown);
    showState();
    draw();
  };

  // The video's or snapshot's size is known once it has loaded; these
  // events do not bubble, so they are caught on the way down.
  const mediaEvents = ["loadedmetadata", "resize", "load"];
  mediaEvents.forEach((type) => thumb.addEventListener(type, draw, true));
  toggle.addEventListener("click", onClick);
  // The video's box can change size without the window doing so, for
  // example when a scrollbar appears; without ResizeObserver, the
  // window's resize is the next best.
  const observer =
    typeof view.ResizeObserver === "function"
      ? new view.ResizeObserver(() => draw())
      : null;
  if (observer) observer.observe(thumb);
  else view.addEventListener?.("resize", draw);
  showState();
  draw();

  return () => {
    removed = true;
    mediaEvents.forEach((type) => thumb.removeEventListener(type, draw, true));
    toggle.removeEventListener("click", onClick);
    if (observer) observer.disconnect();
    else view.removeEventListener?.("resize", draw);
    canvas.remove();
    toggle.hidden = true;
  };
}
