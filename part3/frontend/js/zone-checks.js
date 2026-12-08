// What a drawn zone or line must meet (T3-14, T3-27). The same rules as
// ZoneSave and LineSave in part3/backend/domain/zone_input.py, which check
// them again on save, so keep the two in step. Zones may overlap each
// other, and lines may cross each other and zones.
export const MAX_ZONE_CORNERS = 24;
export const MIN_CORNER_DISTANCE = 0.001;
export const MIN_ZONE_AREA = 0.0001;
export const MAX_ZONE_NAME_LENGTH = 60;
export const MIN_LINE_LENGTH = 0.001;
export const MAX_LINE_NAME_LENGTH = 60;

// How close to zero a cross product may be and still count as zero, to
// allow for rounding.
const TOLERANCE = 1e-12;

// The cross product of a → b and a → point; 0 when they are in line.
function cross(a, b, point) {
  return (b.x - a.x) * (point.y - a.y) - (b.y - a.y) * (point.x - a.x);
}

function onSegment(a, b, point) {
  return (
    Math.abs(cross(a, b, point)) <= TOLERANCE &&
    Math.min(a.x, b.x) - TOLERANCE <= point.x &&
    point.x <= Math.max(a.x, b.x) + TOLERANCE &&
    Math.min(a.y, b.y) - TOLERANCE <= point.y &&
    point.y <= Math.max(a.y, b.y) + TOLERANCE
  );
}

// Whether the segments a–b and c–d cross or touch.
function segmentsMeet(a, b, c, d) {
  const [abC, abD] = [cross(a, b, c), cross(a, b, d)];
  const [cdA, cdB] = [cross(c, d, a), cross(c, d, b)];
  const crosses =
    Math.min(abC, abD) < -TOLERANCE &&
    Math.max(abC, abD) > TOLERANCE &&
    Math.min(cdA, cdB) < -TOLERANCE &&
    Math.max(cdA, cdB) > TOLERANCE;
  return (
    crosses ||
    onSegment(a, b, c) ||
    onSegment(a, b, d) ||
    onSegment(c, d, a) ||
    onSegment(c, d, b)
  );
}

function insideImage(point) {
  return [point.x, point.y].every(
    (value) => Number.isFinite(value) && value >= 0 && value <= 1,
  );
}

function tooCloseCorners(polygon) {
  for (let i = 0; i < polygon.length; i++) {
    for (let j = i + 1; j < polygon.length; j++) {
      const [a, b] = [polygon[i], polygon[j]];
      if (Math.hypot(a.x - b.x, a.y - b.y) < MIN_CORNER_DISTANCE)
        return [i + 1, j + 1];
    }
  }
  return null;
}

function edgeProblem(polygon) {
  const n = polygon.length;
  const edges = polygon.map((point, i) => [point, polygon[(i + 1) % n]]);
  for (let i = 0; i < n; i++) {
    // An edge that turns straight back along the previous one.
    const [before, corner, after] = [
      polygon[(i - 1 + n) % n],
      polygon[i],
      polygon[(i + 1) % n],
    ];
    const backwards =
      (before.x - corner.x) * (after.x - corner.x) +
      (before.y - corner.y) * (after.y - corner.y);
    if (Math.abs(cross(before, corner, after)) <= TOLERANCE && backwards > 0)
      return `The zone's edges turn back on themselves at corner ${i + 1}`;
    for (let j = i + 2; j < n; j++) {
      if (i === 0 && j === n - 1) continue; // They share corner 1.
      if (segmentsMeet(...edges[i], ...edges[j]))
        return "The zone's edges must not cross or touch each other";
    }
  }
  return null;
}

export function zoneArea(polygon) {
  let twice = 0;
  polygon.forEach((p, i) => {
    const q = polygon[(i + 1) % polygon.length];
    twice += p.x * q.y - q.x * p.y;
  });
  return Math.abs(twice) / 2;
}

// A zone's or line's name: not empty and at most maxLength characters.
function nameProblem(kind, name, maxLength) {
  const trimmed = (name ?? "").trim();
  if (!trimmed) return `Give the ${kind} a name`;
  if (trimmed.length > maxLength)
    return `A ${kind} name can be at most ${maxLength} characters, got ${trimmed.length}`;
  return null;
}

// Two of a camera's zones, or two of its lines, must not have the same
// name, compared trimmed and ignoring case. A zone and a line may.
const nameKey = (name) => (name ?? "").trim().toLowerCase();

// Why name cannot be used for a new zone or line, or null: one of others,
// the camera's other zones or lines, already has it.
export function takenNameProblem(kind, name, others) {
  const key = nameKey(name);
  const taken = key && others.find((item) => nameKey(item.name) === key);
  return taken
    ? `Another ${kind} on this camera is already named "${taken.name.trim()}"; choose a different name`
    : null;
}

// One message for each name that more than one of items has. items are
// all the camera's zones, or lines, that a save would keep.
export function duplicateNameProblems(kind, items) {
  const first = new Map();
  const repeated = new Set();
  for (const { name } of items) {
    const key = nameKey(name);
    if (!key) continue;
    if (first.has(key)) repeated.add(first.get(key));
    else first.set(key, name.trim());
  }
  return [...repeated].map(
    (name) =>
      `Two ${kind}s have the same name "${name}"; give each ${kind} on the camera a different name`,
  );
}

// What to correct before the zone can be finished or saved: one message
// for each check that fails, or none. The polygon is open, so its first
// corner is not repeated at the end.
export function zoneProblems({ name, polygon }) {
  const problems = [];
  const named = nameProblem("zone", name, MAX_ZONE_NAME_LENGTH);
  if (named) problems.push(named);

  const n = polygon.length;
  if (n < 3) {
    problems.push(`A zone needs at least 3 corners, got ${n}`);
    return problems;
  }
  if (n > MAX_ZONE_CORNERS)
    problems.push(
      `A zone can have at most ${MAX_ZONE_CORNERS} corners, got ${n}`,
    );
  const outside = polygon.findIndex((point) => !insideImage(point));
  if (outside >= 0) {
    problems.push(
      `Corner ${outside + 1} is outside the image; coordinates go from 0 to 1`,
    );
    return problems;
  }
  const close = tooCloseCorners(polygon);
  if (close)
    problems.push(
      `Corners ${close[0]} and ${close[1]} are too close together; keep them at least ${MIN_CORNER_DISTANCE} apart`,
    );
  const edges = edgeProblem(polygon);
  if (edges) problems.push(edges);
  // The area of a zone whose edges cross means nothing, so skip it.
  else if (zoneArea(polygon) < MIN_ZONE_AREA)
    problems.push(
      `The zone is too small to see; its area must be at least ${MIN_ZONE_AREA} of the image`,
    );
  return problems;
}

// The same for a line. points is [start, end], in the order they were
// clicked, which is the line's direction.
export function lineProblems({ name, points }) {
  const problems = [];
  const named = nameProblem("line", name, MAX_LINE_NAME_LENGTH);
  if (named) problems.push(named);

  if (points.length !== 2) {
    problems.push(
      `A line needs a start and an end point, got ${points.length} ${points.length === 1 ? "point" : "points"}`,
    );
    return problems;
  }
  const [start, end] = points;
  const outside = [
    ...(insideImage(start) ? [] : ["start"]),
    ...(insideImage(end) ? [] : ["end"]),
  ];
  if (outside.length) {
    problems.push(
      outside.length === 2
        ? "The start and end points are outside the image; coordinates go from 0 to 1"
        : `The ${outside[0]} point is outside the image; coordinates go from 0 to 1`,
    );
  } else if (Math.hypot(start.x - end.x, start.y - end.y) < MIN_LINE_LENGTH)
    problems.push(
      `The start and end are too close together; keep them at least ${MIN_LINE_LENGTH} apart`,
    );
  return problems;
}
