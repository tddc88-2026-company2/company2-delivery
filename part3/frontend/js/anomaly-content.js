// What the card and the detail panel say about each anomaly type: its
// headline, the readable "What happened" comparison, and the label and unit
// of its observed value. Pure functions, no DOM, like format.js.
import {
  anomalyTypeLabel,
  fmtDateTime,
  fmtDuration,
  measureText,
  objectLabel,
  significant,
  timeContext,
  timeSlotLabel,
} from "./format.js";

const isMissing = (v) => v === null || v === undefined || v === "";

// Part 2's units, readable. Positions are normalised to the image, so
// speeds are in image units (the width or height of the image) per second.
// They read as in Baselines: 3 significant digits, one decimal for
// angles from 100°, and a decimal below 10 s, so a value just above its
// threshold does not read as equal to it.
const inUnit = (unit) => (v) => measureText(v, unit);
const UNITS = {
  seconds: inUnit("seconds"),
  normalised_image_units_per_s: inUnit("normalised_image_units_per_s"),
  normalised_image_units_per_s2: inUnit("normalised_image_units_per_s2"),
  normalised_image_units_per_s3: inUnit("normalised_image_units_per_s3"),
  degrees: inUnit("degrees"),
  objects: inUnit("objects"),
};

// The observed value of each kind of rule: its label in the detailed data,
// its unit, and the metric Part 2 also stores for it (the same number, so
// that metric gets no row of its own). short is the value without its unit,
// for the thresholds under the bar, where the observed value beside them
// gives the unit once. A duration has none, since it reads with its unit.
const DURATION = {
  label: "Time stayed",
  format: UNITS.seconds,
  metric: "stationary_duration",
};
const SPEED = {
  label: "Top speed",
  format: UNITS.normalised_image_units_per_s,
  metric: "top_speed",
  short: significant,
};
const ACCELERATION = {
  label: "Acceleration",
  format: UNITS.normalised_image_units_per_s2,
  metric: "positive_acceleration",
  short: significant,
};
// T2-04 v2: a collision is measured by the braking of the track that
// braked hard while meeting another.
const BRAKING = {
  label: "Braking",
  format: UNITS.normalised_image_units_per_s2,
  metric: "braking_magnitude",
  short: significant,
};

const TURN_SHARPNESS = {
  label: "Turn sharpness",
  format: UNITS.normalised_image_units_per_s3,
  metric: "lateral_jerk",
  short: significant,
};
const DIRECTION_DIFFERENCE = {
  label: "Difference from the usual direction",
  format: UNITS.degrees,
  metric: "angular_deviation",
};
const AFTER_HOURS = {
  label: "Time stayed after hours",
  format: UNITS.seconds,
};
// The usual maximum of a count is interpolated, such as 3.97. Rounded down
// it stays below the count that passed it: 4 is above "at most 3".
const countOf = (label, metric) => ({
  label,
  format: (v) => String(Math.floor(v)),
  metric,
});

const inZone = (a) => a.zone_name ?? "a zone";
const things = (a) => PLURAL[a.object_type] ?? "objects";

// The weekday and half hour of the baseline: "Thursdays 11:30–12:00".
function usualTime(a) {
  const { weekday, slot } = timeContext(new Date(a.detected_at));
  return `${weekday}s ${timeSlotLabel(slot)}`;
}

const stayed = (a) =>
  `${objectLabel(a.object_type)} stayed ${UNITS.seconds(a.observed_value)}`;

// One entry per anomaly type from Part 2 (part2/internal/processor). The
// headline is shared by the card and the detail panel title. "What
// happened" opens with observed() for durations, which read well as they
// are; speeds in image units do not, so compared() says instead how many
// times the usual maximum they were.
const ANOMALY_CONTENT = {
  // Dwell (DwellRule): people against p99, vehicles and other objects
  // against p95.
  significant_dwell_time: {
    value: DURATION,
    headline: stayed,
    observed: (a) => `Stayed ${UNITS.seconds(a.observed_value)}`,
  },
  unusual_stationary_vehicle: {
    value: DURATION,
    headline: stayed,
    observed: (a) => `Stayed ${UNITS.seconds(a.observed_value)}`,
  },
  unusually_long_duration: {
    value: DURATION,
    headline: stayed,
    observed: (a) => `Stayed ${UNITS.seconds(a.observed_value)}`,
  },
  fast_movement: {
    value: SPEED,
    headline: (a) => `${objectLabel(a.object_type)} moved unusually fast`,
    compared: (times) => `Moved ${times} faster than the usual top speed`,
  },
  suspected_collision: {
    value: BRAKING,
    // The title names the anomaly; the braking is told in What happened.
    headline: () => "Suspected collision",
    compared: (times) =>
      `Braked hard near another object, ${times} harder than the usual maximum`,
  },
  // T2-16 (SuddenMovementRule): positive acceleration against p95.
  sudden_movement: {
    value: ACCELERATION,
    headline: (a) => `${objectLabel(a.object_type)} sped up suddenly`,
    compared: (times) => `Accelerated ${times} harder than the usual maximum`,
  },
  sudden_direction_change: {
    value: TURN_SHARPNESS,
    headline: (a) => `${objectLabel(a.object_type)} changed direction suddenly`,
    compared: (times) =>
      `Changed direction ${times} more sharply than the usual maximum`,
  },
  unusual_direction: {
    value: DIRECTION_DIFFERENCE,
    headline: (a) =>
      `${objectLabel(a.object_type)} moved in an unusual direction`,
    observed: (a) =>
      `Moved ${DIRECTION_DIFFERENCE.format(a.observed_value)} away from the usual direction`,
  },
  after_hours_loitering: {
    value: AFTER_HOURS,
    headline: (a) => `${objectLabel(a.object_type)} stayed after hours`,
    observed: (a) => `Stayed ${UNITS.seconds(a.observed_value)} after hours`,
  },
  // Counts of one object class in a zone, within 3 s and 20 s for the
  // first two.
  sudden_group_movement: {
    value: countOf("Moved suddenly together", "affected_object_count"),
    headline: (a) => `Group of ${things(a)} moved suddenly in ${inZone(a)}`,
    observed: (a) =>
      `${a.observed_value} ${things(a)} moved suddenly within 3 s in ${inZone(a)}`,
  },
  sudden_crowd_disappearance: {
    value: countOf("Drop in number", "count_decrease"),
    headline: (a) => `Crowd suddenly disappeared from ${inZone(a)}`,
    observed: (a) =>
      `The number of ${things(a)} in ${inZone(a)} dropped by ${a.observed_value} within 20 s`,
  },
  unusual_zone_occupancy: {
    value: countOf("Number in the zone", "occupancy_count"),
    headline: (a) => `Unusually many ${things(a)} in ${inZone(a)}`,
    observed: (a) =>
      `The number of ${things(a)} in ${inZone(a)} reached ${a.observed_value}`,
  },
};

// A normalised image position (0.0–1.0) in words: {x: 0.58, y: 0.28} ->
// "58% from the left, 28% from the top". Null when it is missing.
export function positionText(position) {
  const { x, y } = position ?? {};
  if (typeof x !== "number" || typeof y !== "number") return null;
  const percent = (v) => `${Math.round(v * 100)}%`;
  return `${percent(x)} from the left, ${percent(y)} from the top`;
}

const timeText = (iso) => iso && fmtDateTime(new Date(iso));

// The source track ID of the event's track with role, if any.
const trackWithRole = (a, role) =>
  (a.tracks ?? []).find((track) => track.role === role)?.track_id;

// The side of a line a track came from and went to (T2-28).
const CROSSING = {
  a_to_b: "from side A to side B",
  b_to_a: "from side B to side A",
};

// Boolean events: bags (bag_handover, unattended_item, bag_picked_up),
// zone entries and exits and line crossings (T2-26 to T2-28), possible
// tailgating (T2-09), sounds above the camera's threshold (T2-24), posture
// changes (T2-23), possible falls (T2-07) and unexpected classes in a zone
// (T2-22). They are rule-based, with nothing to compare with. Most store
// observed_value 1 for "it happened", so they have a headline and What
// happened text and, instead of value rows, rows from the event's attributes
// and tracks (the Part 2 contract: positions are mirrored as
// attributes.position). A headline or text is a string, or a function of the
// anomaly.
const BAG_EVENTS = {
  bag_handover: {
    headline: "Bag handed over",
    happened: "A bag was passed from one person to another.",
    rows: (at, a) => [
      ["Handed over at", positionText(at.position)],
      ["Given by", trackWithRole(a, "giver") ?? at.previous_owner_track_id],
      ["Received by", trackWithRole(a, "receiver") ?? at.new_owner_track_id],
      ["Bag", trackWithRole(a, "subject")],
      [
        "Confidence",
        typeof at.confidence === "number"
          ? `${Math.round(at.confidence * 100)}%`
          : null,
      ],
    ],
  },
  unattended_item: {
    headline: "Bag left unattended",
    happened:
      "A person stopped carrying a bag and walked away from where it was last seen.",
    rows: (at) => [
      ["Bag last seen at", positionText(at.detachment_position ?? at.position)],
      ["Bag last seen", timeText(at.detachment_time)],
      ["Person was then at", positionText(at.current_human_position)],
    ],
  },
  bag_picked_up: {
    headline: "Bag picked up",
    happened:
      "A person who had been seen without a bag was then seen carrying one.",
    rows: (at) => [
      ["Picked up at", positionText(at.pickup_position ?? at.position)],
    ],
  },
  entered_zone: {
    headline: (a) =>
      `${objectLabel(a.object_type)} entered ${a.zone_name ?? "a zone"}`,
    happened: (a) =>
      `${objectLabel(a.object_type)} entered the zone${a.zone_name ? ` ${a.zone_name}` : ""}.`,
    rows: (at) => [["Entered at", positionText(at.position)]],
  },
  exited_zone: {
    headline: (a) =>
      `${objectLabel(a.object_type)} left ${a.zone_name ?? "a zone"}`,
    happened: (a) =>
      `${objectLabel(a.object_type)} left the zone${a.zone_name ? ` ${a.zone_name}` : ""}.`,
    rows: (at) => [["Left at", positionText(at.position)]],
  },
  line_crossed: {
    headline: (a) =>
      `${objectLabel(a.object_type)} crossed ${a.line_name ?? "a line"}`,
    happened: (a) =>
      `${objectLabel(a.object_type)} crossed the line${a.line_name ? ` ${a.line_name}` : ""}${
        CROSSING[a.attributes?.direction]
          ? ` ${CROSSING[a.attributes.direction]}`
          : ""
      }.`,
    rows: (at) => [
      ["Crossed at", positionText(at.position)],
      ["Direction", CROSSING[at.direction] ?? null],
    ],
  },
  // The outline's height divided by its width, before and after.
  posture_change: {
    headline: (a) => `${objectLabel(a.object_type)} changed posture`,
    happened: (a) => {
      const { aspect_ratio: after, aspect_ratio_before: before } =
        a.attributes ?? {};
      const who = objectLabel(a.object_type);
      if (after < before)
        return `${who} went to a lower posture, for example by sitting down or falling.`;
      if (after > before)
        return `${who} went to a more upright posture, for example by standing up.`;
      return `${who} changed posture suddenly.`;
    },
    rows: (at) => [
      ["Height to width before", ratioText(at.aspect_ratio_before)],
      ["Height to width after", ratioText(at.aspect_ratio)],
      ["Seen at", positionText(at.position)],
    ],
  },
  // A lower posture, then no movement for 10 s (T2-07). Part 2 stores
  // how long that was when it decided, not how long it lasted in the end.
  possible_fall: {
    headline: (a) => `Possible fall${a.zone_name ? ` in ${a.zone_name}` : ""}`,
    happened: (a) =>
      `${objectLabel(a.object_type)} went to a lower posture and then stayed still for more than 10 s.`,
    rows: (at) => [
      ["Height to width before", ratioText(at.aspect_ratio_before)],
      ["Height to width after", ratioText(at.aspect_ratio)],
      ["Seen at", positionText(at.position)],
    ],
  },
  // A class whose usual maximum in the zone is 0 at this time (T2-22).
  unexpected_object_class_in_zone: {
    headline: (a) =>
      `Unexpected ${objectLabel(a.object_type).toLowerCase()} in ${inZone(a)}`,
    happened: (a) =>
      `${objectLabel(a.object_type)} seen in ${inZone(a)}, where ` +
      `${PLURAL[a.object_type] ?? "objects of this kind"} are not normally seen on ${usualTime(a)}.`,
    rows: (at) => [["Number in the zone", at.object_count ?? null]],
  },
  // Two tracks near each other crossed a line that detects tailgating in
  // the same direction, close together (T2-09). The camera cannot know
  // whether anyone had permission, so it is only possible tailgating.
  tailgating: {
    headline: (a) => `Possible tailgating at ${a.line_name ?? "a line"}`,
    happened: (a) => {
      const at = a.attributes ?? {};
      const gap = secondsText(at.gap_seconds);
      return (
        `Two objects that were near each other crossed the line${a.line_name ? ` ${a.line_name}` : ""}` +
        (gap ? ` ${gap} apart` : " close together") +
        (CROSSING[at.direction]
          ? `, both ${CROSSING[at.direction]}`
          : ", in the same direction") +
        ". The camera cannot tell whether either had permission."
      );
    },
    rows: (at) => [
      ["Crossed first", at.first_track_id ?? null],
      ["Crossed second", at.second_track_id ?? null],
      ["Time between", secondsText(at.gap_seconds)],
      ["Direction", CROSSING[at.direction] ?? null],
      ["Second crossed at", positionText(at.position)],
    ],
  },
  unusual_sound_level: {
    headline: (a) => {
      const level = levelText(soundLevelOf(a));
      return level ? `Sound up to ${level}` : "Loud sound";
    },
    happened: (a) => {
      const at = a.attributes ?? {};
      const length = lengthText(at);
      const level = levelText(at);
      return (
        "The sound level went above the camera's threshold" +
        (length ? ` for ${length}` : "") +
        (level ? `, at most ${level}` : "") +
        "." +
        (at.reached_max_length
          ? " It was still going on when it was reported."
          : "")
      );
    },
    rows: (at) => [
      ["Highest level", levelText(at)],
      ["Length", lengthText(at)],
      ["Audio input", at.audio_source || null],
    ],
  },
};

// A sound's highest level, "68 dBA", or null when the camera reported
// none before the sound reached the maximum length (T1-20).
const levelText = (at) =>
  typeof at.max_level_dba === "number"
    ? `${Math.round(at.max_level_dba)} dBA`
    : null;

// The anomaly list has no attributes, so a card reads the level from the
// observed value, where Part 2 stores it; 1 there means no level.
const soundLevelOf = (a) => ({
  max_level_dba:
    a.attributes?.max_level_dba ??
    (a.observed_value > 1 ? a.observed_value : null),
});

const ratioText = (ratio) =>
  typeof ratio === "number" ? ratio.toFixed(2) : null;

// The time between two crossings, "1.6 s", or null.
const secondsText = (seconds) =>
  typeof seconds === "number" ? `${seconds.toFixed(1)} s` : null;

const lengthText = (at) =>
  typeof at.duration_seconds === "number"
    ? fmtDuration(at.duration_seconds)
    : null;

const textOf = (text, a) => (typeof text === "function" ? text(a) : text);

// Label/value pairs from a bag event's attributes and tracks, for the
// detailed data. Missing values are null; the caller leaves them out.
export function eventRows(a) {
  return BAG_EVENTS[a.anomaly_type]?.rows(a.attributes ?? {}, a) ?? [];
}

const PLURAL = {
  human: "people",
  car: "cars",
  bus: "buses",
  truck: "trucks",
  bike: "bikes",
  vehicle: "vehicles",
  vehicleother: "other vehicles",
  head: "heads",
  bag: "bags",
};

// The content of a type with an observed value, or null: unknown types and
// anomalies without a value fall back to Part 2's explanation.
function contentFor(a) {
  const content = ANOMALY_CONTENT[a.anomaly_type];
  return content && !isMissing(a.observed_value) ? content : null;
}

// The headline of an anomaly, shared by its card and the detail panel so
// the two always match: "Human stayed 1 min 22 s", "Car moved unusually
// fast", "Bag left unattended". Other types use Part 2's explanation, or
// the anomaly type. Plain text: callers escape it or use textContent.
export function anomalyHeadline(a) {
  const content = contentFor(a);
  if (content) return content.headline(a);
  const bag = BAG_EVENTS[a.anomaly_type];
  if (bag) return textOf(bag.headline, a);
  return a.explanation || anomalyTypeLabel(a.anomaly_type, a.anomaly_type_name);
}

// Headline for a non-anomaly event shared by the Event log row and detail panel.
export function normalEventHeadline(e) {
  if (e.object_type && e.object_type !== "unknown" && e.event_type) {
    return `${objectLabel(e.object_type)} — ${e.event_type}`;
  }
  return e.event_type || "Normal event";
}

// The readable lede of What happened: the comparison for measured types,
// the fixed sentence for bag events. Null otherwise; the caller then uses
// Part 2's explanation.
export function whatHappened(a) {
  const bag = BAG_EVENTS[a.anomaly_type];
  return comparisonSentence(a) ?? (bag ? textOf(bag.happened, a) : null);
}

// An anomaly above a user's own limit where the system had no baseline
// yet (T3-31): its threshold is the limit, not a usual maximum.
export const isUserLimit = (a) => a?.score_method === "user_limit";

// An anomaly above a threshold that a user chose for a learned baseline
// (T3-24): P95, P99 or the user's own value instead of the rule's own
// threshold. Part 2 stores this with the anomaly when it flags it;
// an anomaly flagged before that says nothing and reads as the usual
// maximum.
const USER_THRESHOLDS = ["p95", "p99", "value"];
export const isUserThreshold = (a) =>
  !isUserLimit(a) && USER_THRESHOLDS.includes(a?.threshold_source);

// What the anomaly's threshold is called in a sentence.
export function thresholdName(a) {
  if (isUserLimit(a)) return "your limit";
  return isUserThreshold(a) ? "your threshold" : "usual max";
}

// The rule's own threshold beside a user's, or null: when no user chose
// the threshold, when nothing was learned, or when both are the same.
function learnedThreshold(a) {
  const learned = a?.default_threshold;
  if (!isUserThreshold(a)) return null;
  if (typeof learned !== "number" || !(learned > 0)) return null;
  return learned === a.threshold_value ? null : learned;
}

// False for bag events, whose observed value only says that they happened.
export function hasMeasuredValue(type) {
  return !Object.hasOwn(BAG_EVENTS, type);
}

// How many times the usual maximum a value was, from the values themselves
// rather than the score (Part 2 caps it at 1): "about 1.8 times", or
// "slightly" when that rounds to 1.0, so a value just past the maximum is
// not overstated.
function timesText(observed, usual) {
  const times = (observed / usual).toFixed(1);
  return times === "1.0" ? "slightly" : `about ${times} times`;
}

// A readable comparison with the usual maximum for the object type, weekday
// and time slot, e.g. "Stayed 2 min 1 s; normally at most 2 min for cars
// here on Thursdays 11:30–12:00." or "Moved about 1.8 times faster than the
// usual top speed for cars here on Wednesdays 17:30–18:00." Null when there
// is nothing to compare (an unknown type, no threshold); the caller then
// uses Part 2's explanation.
export function comparisonSentence(a) {
  const content = contentFor(a);
  if (!content || !(a.threshold_value > 0)) return null;
  if (isUserLimit(a)) {
    const observed = content.observed
      ? content.observed(a)
      : `${content.value.label} ${content.value.format(a.observed_value)}`;
    return (
      `${observed}, above your limit of ${content.value.format(a.threshold_value)}. ` +
      "The system has not learned what is normal here yet."
    );
  }
  if (isUserThreshold(a)) return userThresholdSentence(a, content);
  const comparison = content.compared
    ? content.compared(timesText(a.observed_value, a.threshold_value))
    : `${content.observed(a)}; normally at most ` +
      content.value.format(a.threshold_value);
  return `${comparison} for ${things(a)} here on ${usualTime(a)}.`;
}

// "Stayed 5 min 1 s, above your threshold of 4 min for cars here on
// Tuesdays 16:00–16:30. The usual maximum is 5 min." The threshold is
// the user's, so it is not called what is normal; the usual maximum is
// named beside it when it differs.
function userThresholdSentence(a, content) {
  const { format, label } = content.value;
  const observed = content.observed
    ? content.observed(a)
    : `${label} ${format(a.observed_value)}`;
  const learned = learnedThreshold(a);
  return (
    `${observed}, above your threshold of ${format(a.threshold_value)} ` +
    `for ${things(a)} here on ${usualTime(a)}.` +
    (learned === null ? "" : ` The usual maximum is ${format(learned)}.`)
  );
}

// The observed value against the usual maximum, for the bar in "Comparison
// with what is normal": both values in their unit and where each
// sits on a scale that leaves room past the larger one. Null when there is
// nothing to compare: a type without a measured value, or a missing value.
// The bar is the observed value and the line the threshold. When a
// user chose the threshold, learned is the usual maximum beside it. A
// normal event has its bar as an anomaly does.
export function comparisonValues(a) {
  const value = measuredValue(a);
  const observed = a.observed_value;
  const usual = a.threshold_value;
  const isNumber = (v) => typeof v === "number" && Number.isFinite(v);
  if (!value || !isNumber(observed) || observed < 0) return null;
  if (!isNumber(usual) || usual <= 0) return null;
  const learned = learnedThreshold(a);
  const scale = Math.max(observed, usual, learned ?? 0) * 1.25;
  // The observed value has its unit. The thresholds beside it are in the
  // same unit and leave it out. What happened does not always give it: a
  // speed's sentence says how many times the usual maximum it was.
  const format = value.short ?? value.format;
  return {
    label: value.label,
    observed: value.format(observed),
    usual: format(usual),
    // What the second value is: the usual maximum, or the user's own.
    usualLabel: thresholdName(a),
    observedPercent: (observed / scale) * 100,
    usualPercent: (usual / scale) * 100,
    above: observed > usual,
    ...(learned === null
      ? {}
      : {
          learned: format(learned),
          learnedPercent: (learned / scale) * 100,
        }),
  };
}

// The label, formatter and duplicate metric of a type's observed value, or
// null for a type without its own.
export function anomalyValue(type) {
  return ANOMALY_CONTENT[type]?.value ?? null;
}

// The observed value of a normal event, by its event type's code:
// the event types whose value Part 2 compares with a threshold, as
// MEASURED_VALUES in part3/backend/domain/statistics.py stores them.
const NORMAL_EVENT_VALUES = {
  loitering: DURATION,
  after_hours_loitering: AFTER_HOURS,
  fast_movement: SPEED,
  suspected_collision: BRAKING,
  sudden_movement: ACCELERATION,
  sudden_direction_change: TURN_SHARPNESS,
};

// What anomalyValue gives for an anomaly, also for a normal event.
export function measuredValue(a) {
  if (a.anomaly_type) return anomalyValue(a.anomaly_type);
  const code = a.event_type_code;
  return Object.hasOwn(NORMAL_EVENT_VALUES, code ?? "")
    ? NORMAL_EVENT_VALUES[code]
    : null;
}

// A metric value in its readable unit: "1 min 22 s", "1.7 image units/s".
// An unknown unit is shown with spaces instead of underscores.
export function metricText(value, unit) {
  const format = UNITS[unit];
  if (format) return format(value);
  const number = String(Number(value.toFixed(2)));
  return unit ? `${number} ${String(unit).replace(/_/g, " ")}` : number;
}
