"""Tests for the start page's AI summary of a day (T3-30).

The AI service is replaced by a fake client and the database by a fake
repository, so no test calls the network or needs an API key. The
PostgreSQL tests read a day when TEST_POSTGRES_DSN is set, one also
stores its summary when migration 000026 is applied, and both roll
back.
"""

import os
from dataclasses import replace
from datetime import date, datetime, timedelta, timezone
from unittest.mock import AsyncMock
from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from config import AiSettings
from domain.day_facts import (
    DayData,
    DayGroup,
    EarlierDay,
    HealthPeriod,
    HighAnomaly,
    TIME_ZONE,
    build_facts,
    day_window,
    earlier_windows,
)
from repositories.postgres_repo import (
    _ANOMALIES,
    _DAY_SAVED_EVENTS,
    _EVENT_OCCURRED_AT,
    PostgresRepo,
)
from services.ai import AiError, AiErrorKind, AiReply
from services.day_summary import (
    MAX_WORDS,
    MIN_INTERVAL,
    SUMMARY_INSTRUCTIONS,
    TOO_LONG_MESSAGE,
    UNVERIFIED_MESSAGE,
    DaySummarizer,
    DaySummaryError,
    DaySummaryReply,
    SummaryPoint,
    check_reply,
    unverified_parts,
)

client = TestClient(main.app)

ENTRANCE = UUID("00000000-0000-0000-0000-0000000000c1")
LOADING = UUID("00000000-0000-0000-0000-0000000000c2")
GATE = UUID("00000000-0000-0000-0000-0000000000a1")

SATURDAY = date(2026, 11, 21)
# Sunday 22 November 2026, 14:16 in Stockholm.
NOW = datetime(2026, 11, 22, 13, 16, tzinfo=timezone.utc)


def at(day, hour, minute=0):
    return datetime(
        day.year, day.month, day.day, hour, minute, tzinfo=TIME_ZONE
    )


def group(**overrides):
    values = dict(
        hour=14,
        anomaly_type="bag_picked_up",
        event_type_id=6,
        event_type="Bag picked up",
        camera_id=ENTRANCE,
        camera_name="Entrance camera",
        zone_id=None,
        zone_name=None,
        severity="high",
        saved=False,
        has_notes=False,
        count=1,
    )
    values.update(overrides)
    return DayGroup(**values)


def busy_saturday():
    return DayData(
        groups=[
            group(count=4),
            group(
                hour=9,
                anomaly_type="significant_dwell_time",
                event_type_id=1,
                event_type="Loitering",
                camera_id=LOADING,
                camera_name="Loading Bay",
                zone_id=GATE,
                zone_name="Gate",
                severity="medium",
                count=3,
            ),
            group(hour=10, severity="low", saved=True, has_notes=True),
            group(hour=10, severity="low", saved=True, count=2),
        ],
        high=[
            HighAnomaly(
                detected_at=at(SATURDAY, 14, 8),
                anomaly_type="bag_picked_up",
                event_type_id=6,
                event_type="Bag picked up",
                camera_id=ENTRANCE,
                camera_name="Entrance camera",
                zone_id=None,
                zone_name=None,
                object_type="human",
            )
        ],
        health=[
            HealthPeriod(
                camera_id=ENTRANCE,
                camera_name="Entrance camera",
                health_type="blur",
                started_at=at(SATURDAY, 13, 36),
                ended_at=at(SATURDAY, 13, 46),
            )
        ],
        earlier=[
            EarlierDay(count=6, ran=True),
            EarlierDay(count=8, ran=True),
            EarlierDay(count=0, ran=False),
            EarlierDay(count=0, ran=False),
        ],
    )


def saturday_facts():
    return build_facts(day_window(SATURDAY, NOW), busy_saturday())


# --------------------------------------------------------------- facts


def test_u3_30_02_the_facts_cover_what_the_summary_states():
    facts = saturday_facts()
    text = facts.text()

    assert facts.total == 10
    assert "Day: Saturday 21 November 2026." in text
    assert "The facts cover the whole day." in text
    # The total against the usual Saturday, from days the system ran.
    assert (
        "F1: 10 anomalies (High 4, Medium 3, Low 3). A usual Saturday has "
        "7 anomalies (the average of the 2 earlier Saturdays with data), "
        "so this day has 3 more (43% more)." in text
    )
    # What stands out: types, cameras, zones and the busiest hours.
    assert "Type Bag picked up: 7 of the day's anomalies." in text
    assert (
        "Type Significant dwell time (Loitering events): 3 of the day's"
        in text
    )
    assert "Camera Entrance camera: 7 of the day's anomalies." in text
    assert "Zone Gate on Loading Bay: 3 of the day's anomalies." in text
    assert "Hour 14:00–15:00: 4 anomalies, one of the busiest hours." in text
    # The most severe anomalies, camera health and the saved ones.
    assert (
        "High anomaly at 14:08, among the most severe of the day: Bag "
        "picked up (Human, camera Entrance camera)." in text
    )
    assert (
        "Camera health of Entrance camera: Blurred image from 13:36 to "
        "13:46." in text
    )
    assert "3 anomalies of the day are saved; 1 of them has notes." in text


@pytest.mark.parametrize(
    "saved_events, text",
    [
        (
            1,
            "3 anomalies of the day are saved; 1 of them has notes. "
            "1 normal event of the day is saved.",
        ),
        (
            2,
            "3 anomalies of the day are saved; 1 of them has notes. "
            "2 normal events of the day are saved.",
        ),
    ],
)
def test_579_the_saved_fact_names_saved_normal_events_apart(
    saved_events, text
):
    """The fact's link opens Saved, which lists saved normal events with
    the saved anomalies, so the fact names them, apart from the
    anomalies it counts."""
    data = busy_saturday()
    data.saved_events = saved_events

    facts = build_facts(day_window(SATURDAY, NOW), data)

    [fact] = [f for f in facts.facts if f.filters == {"view": "saved"}]
    assert fact.text == text
    # The anomalies are counted as before.
    assert facts.total == 10


def test_579_saved_normal_events_alone_still_get_their_fact():
    data = busy_saturday()
    data.groups = [g for g in data.groups if not g.saved]
    data.saved_events = 1

    facts = build_facts(day_window(SATURDAY, NOW), data)

    [fact] = [f for f in facts.facts if f.filters == {"view": "saved"}]
    assert fact.text == "1 normal event of the day is saved."


def test_579_saved_events_are_counted_in_the_day_only():
    """From the day's start ($1) up to its end ($2), by when the event
    happened, and only events without an anomaly."""
    assert (
        f"WHERE {_EVENT_OCCURRED_AT} >= $1 AND {_EVENT_OCCURRED_AT} < $2"
        in _DAY_SAVED_EVENTS
    )
    # An event marked as normal counts as one (_ANOMALIES).
    assert (
        f"AND NOT EXISTS (SELECT 1 FROM {_ANOMALIES} a\n"
        "                      WHERE a.event_id = e.event_id)"
    ) in _DAY_SAVED_EVENTS


@pytest.mark.anyio
async def test_579_the_day_data_counts_saved_events_of_its_window():
    start = at(SATURDAY, 0)
    end = at(SATURDAY + timedelta(days=1), 0)
    counted = []

    class Connection:
        async def fetch(self, query, *args):
            return []

        async def fetchval(self, query, *args):
            counted.append((query, args))
            return 2

    class Pool:
        def acquire(self):
            return self

        async def __aenter__(self):
            return Connection()

        async def __aexit__(self, *_):
            return False

    data = await PostgresRepo(Pool()).get_day_data(start, end, [], 3, 5)

    assert data.saved_events == 2
    assert counted == [(_DAY_SAVED_EVENTS, (start, end))]


def test_579_without_saved_items_there_is_no_saved_fact():
    data = busy_saturday()
    data.groups = [g for g in data.groups if not g.saved]

    facts = build_facts(day_window(SATURDAY, NOW), data)

    assert not [f for f in facts.facts if f.filters == {"view": "saved"}]


def unnamed_cameras_day():
    """Anomalies on two cameras without a name, as the repository
    returns them also for Part 2's placeholder name, and on one
    camera with a real name that starts with "Camera"."""
    blur = dict(
        health_type="blur",
        started_at=at(SATURDAY, 13, 36),
        ended_at=at(SATURDAY, 13, 46),
    )
    return DayData(
        groups=[
            group(camera_name=None, count=3),
            group(camera_id=LOADING, camera_name=None, count=2),
            group(camera_id=GATE, camera_name="Camera 1", count=1),
        ],
        health=[
            HealthPeriod(camera_id=ENTRANCE, camera_name=None, **blur),
            HealthPeriod(camera_id=LOADING, camera_name=None, **blur),
        ],
    )


def test_u3_30_02_cameras_without_a_name_are_told_apart():
    facts = build_facts(day_window(SATURDAY, NOW), unnamed_cameras_day())

    text = facts.text()

    # The end of the UUID, as the dashboard shows it, not "Camera
    # Unnamed camera" or "a camera" for both.
    assert "Camera …00c1: 3 of the day's anomalies." in text
    assert "Camera …00c2: 2 of the day's anomalies." in text
    assert (
        "Camera health of Camera …00c1: Blurred image from 13:36 to 13:46."
        in text
    )
    assert (
        "Camera health of Camera …00c2: Blurred image from 13:36 to 13:46."
        in text
    )
    # A real name is kept, without "Camera" twice.
    assert ": Camera 1: 1 of the day's anomalies." in text
    assert "Camera Camera" not in text
    # The summary may name them as the facts do.
    assert (
        unverified_parts(
            "Camera …00c1 had 3 anomalies and Camera …00c2 had 2.", facts
        )
        == []
    )


def test_u3_30_03_each_fact_has_the_event_log_filters_of_its_anomalies():
    facts = saturday_facts().facts
    assert facts[0].filters == {}
    filters = [fact.filters for fact in facts]
    assert {"anomaly_type": "bag_picked_up", "event_type_id": "6"} in filters
    assert {"camera_id": str(ENTRANCE)} in filters
    assert {"zone_id": str(GATE)} in filters
    assert {"start_time": "14:00", "end_time": "14:59"} in filters
    assert {
        "anomaly_type": "bag_picked_up",
        "camera_id": str(ENTRANCE),
        "start_time": "14:08",
        "end_time": "14:08",
    } in filters
    # The Event log's end time includes its whole minute.
    assert {
        "camera_id": str(ENTRANCE),
        "start_time": "13:36",
        "end_time": "13:45",
    } in filters
    assert {"view": "saved"} in filters


def fast_movement(minute, camera_id=LOADING, camera_name="Loading Bay"):
    return HighAnomaly(
        detected_at=at(SATURDAY, 5, minute),
        anomaly_type="fast_movement",
        event_type_id=None,
        event_type=None,
        camera_id=camera_id,
        camera_name=camera_name,
        zone_id=None,
        zone_name=None,
        object_type="human",
    )


def test_u3_30_02_the_high_anomalies_of_a_type_on_a_camera_are_counted():
    # 4 High fast movements on Loading Bay, only 3 of them listed, and
    # 1 on Entrance camera that is not listed.
    high = dict(
        anomaly_type="fast_movement",
        event_type_id=None,
        event_type=None,
        hour=5,
    )
    data = DayData(
        groups=[
            group(
                **high, camera_id=LOADING, camera_name="Loading Bay", count=3
            ),
            group(
                **high,
                camera_id=LOADING,
                camera_name="Loading Bay",
                zone_id=GATE,
                zone_name="Gate",
            ),
            group(
                **high,
                severity="low",
                camera_id=LOADING,
                camera_name="Loading Bay",
                count=5,
            ),
            group(**high, count=1),
        ],
        high=[fast_movement(27), fast_movement(27), fast_movement(29)],
    )
    facts = build_facts(day_window(SATURDAY, NOW), data)
    counted = [fact for fact in facts.facts if fact.text.endswith(" in all.")]

    assert [(fact.text, fact.filters) for fact in counted] == [
        (
            "4 High anomalies of type Fast movement on camera Loading Bay "
            "in all.",
            {"anomaly_type": "fast_movement", "camera_id": str(LOADING)},
        )
    ]
    # Before the listed ones, so the model reads the number first.
    texts = [fact.text for fact in facts.facts]
    assert texts.index(counted[0].text) < next(
        index
        for index, text in enumerate(texts)
        if text.startswith("High anomaly at")
    )
    assert (
        unverified_parts(
            "4 High Fast movement anomalies on camera Loading Bay, the "
            "most severe at 05:27 and 05:29.",
            facts,
        )
        == []
    )
    # The listed ones may not be counted.
    assert unverified_parts(
        "Three High Fast movement anomalies on Loading Bay.", facts
    ) == ["Three"]


def test_u3_30_02_the_listed_high_anomalies_are_the_most_severe_not_first():
    # High anomalies at 08:40 (score 1.05), 09:12 (1.1), 14:08
    # (2.4) and 16:30 (1.5). The repository returns the 3 with the
    # highest score, in score order, so 08:40 is not listed.
    data = DayData(
        groups=[
            group(
                anomaly_type="fast_movement",
                event_type_id=None,
                event_type=None,
                camera_id=LOADING,
                camera_name="Loading Bay",
                count=4,
            )
        ],
        high=[
            replace(fast_movement(0), detected_at=at(SATURDAY, 14, 8)),
            replace(fast_movement(0), detected_at=at(SATURDAY, 16, 30)),
            replace(fast_movement(0), detected_at=at(SATURDAY, 9, 12)),
        ],
        health=[],
        earlier=[],
    )
    facts = build_facts(day_window(SATURDAY, NOW), data)
    listed = [
        fact.text
        for fact in facts.facts
        if fact.text.startswith("High anomaly at")
    ]

    # In time order, and each says it is among the most severe.
    assert listed == [
        "High anomaly at 09:12, among the most severe of the day: Fast "
        "movement (Human, camera Loading Bay).",
        "High anomaly at 14:08, among the most severe of the day: Fast "
        "movement (Human, camera Loading Bay).",
        "High anomaly at 16:30, among the most severe of the day: Fast "
        "movement (Human, camera Loading Bay).",
    ]
    assert "first" not in facts.text().casefold()


def test_u3_30_02_two_event_types_of_one_anomaly_type_are_counted_apart():
    # From a review: on Loading Bay, 2 High Unusually long duration
    # anomalies for Loitering and 3 for Stationary object, and only a
    # Loitering one listed. The count must be 2, not 5.
    duration = dict(
        anomaly_type="unusually_long_duration",
        camera_id=LOADING,
        camera_name="Loading Bay",
    )
    data = DayData(
        groups=[
            group(
                **duration, event_type_id=1, event_type="Loitering", count=2
            ),
            group(
                **duration,
                event_type_id=2,
                event_type="Stationary object",
                count=3,
            ),
        ],
        high=[
            HighAnomaly(
                detected_at=at(SATURDAY, 10),
                anomaly_type="unusually_long_duration",
                event_type_id=1,
                event_type="Loitering",
                camera_id=LOADING,
                camera_name="Loading Bay",
                zone_id=None,
                zone_name=None,
                object_type="human",
            )
        ],
    )
    facts = build_facts(day_window(SATURDAY, NOW), data)
    counted = [fact for fact in facts.facts if fact.text.endswith(" in all.")]

    # Named as the type facts name it, and linked to its event type.
    assert [(fact.text, fact.filters) for fact in counted] == [
        (
            "2 High anomalies of type Unusually long duration (Loitering "
            "events) on camera Loading Bay in all.",
            {
                "anomaly_type": "unusually_long_duration",
                "event_type_id": "1",
                "camera_id": str(LOADING),
            },
        )
    ]
    assert (
        "Type Unusually long duration (Loitering events): 2 of the day's "
        "anomalies." in [fact.text for fact in facts.facts]
    )
    assert (
        unverified_parts(
            "Loading Bay had 2 High Unusually long duration anomalies for "
            "Loitering.",
            facts,
        )
        == []
    )


def test_u3_30_04_today_is_summarized_so_far():
    window = day_window(date(2026, 11, 22), NOW)
    facts = build_facts(window, DayData(earlier=[EarlierDay(9, True)]))

    assert window.so_far
    assert window.end == NOW
    assert facts.quiet
    assert (
        "The day is not over: the facts cover it so far, until 14:16."
        in facts.text()
    )
    assert "until the same time" in facts.facts[0].text
    # The earlier Sundays are compared until the same clock time.
    start, end = earlier_windows(window)[0]
    assert start == at(date(2026, 11, 15), 0)
    assert end.astimezone(TIME_ZONE).strftime("%Y-%m-%d %H:%M") == (
        "2026-11-15 14:16"
    )


def test_today_is_compared_until_the_same_clock_time_across_dst():
    # Tuesday 31 March 2026 is in summer time, the earlier Tuesdays in
    # winter time: each is compared until 14:16 on its own clock.
    now = datetime(2026, 3, 31, 14, 16, tzinfo=TIME_ZONE)
    window = day_window(date(2026, 3, 31), now)
    ends = [end for _, end in earlier_windows(window)]
    local = [end.astimezone(TIME_ZONE).strftime("%d %H:%M") for end in ends]
    assert local == ["24 14:16", "17 14:16", "10 14:16", "03 14:16"]
    assert window.end.utcoffset() == timedelta(hours=2)
    assert ends[0].utcoffset() == timedelta(hours=1)


def _health_filters(window, started_at, ended_at):
    period = HealthPeriod(
        camera_id=ENTRANCE,
        camera_name="Entrance camera",
        health_type="blur",
        started_at=started_at,
        ended_at=ended_at,
    )
    facts = build_facts(window, DayData(health=[period]))
    return next(f.filters for f in facts.facts if f.filters.get("camera_id"))


def test_a_health_period_that_ends_where_it_starts_keeps_a_valid_range():
    window = day_window(SATURDAY, NOW)
    start = at(SATURDAY, 14)
    filters = _health_filters(window, start, start)
    assert (filters["start_time"], filters["end_time"]) == ("14:00", "14:00")


def test_today_summarized_at_midnight_keeps_a_valid_health_range():
    midnight = at(date(2026, 11, 22), 0)
    window = day_window(date(2026, 11, 22), midnight)
    filters = _health_filters(window, at(SATURDAY, 20), None)
    assert (filters["start_time"], filters["end_time"]) == ("00:00", "00:00")


def test_a_day_after_today_cannot_be_summarized():
    with pytest.raises(ValueError):
        day_window(date(2026, 11, 23), NOW)


def test_a_finished_day_covers_midnight_to_midnight():
    window = day_window(SATURDAY, NOW)
    assert not window.so_far
    assert window.start == at(SATURDAY, 0)
    assert window.end == at(date(2026, 11, 22), 0)


def test_without_an_earlier_running_weekday_there_is_no_usual_day():
    facts = build_facts(
        day_window(SATURDAY, NOW), DayData(earlier=[EarlierDay(0, False)])
    )
    assert (
        facts.facts[0].text
        == "0 anomalies. There is no earlier Saturday to compare with."
    )


# --------------------------------------------------------------- checks


def test_u3_30_05_the_facts_numbers_times_and_names_pass():
    facts = saturday_facts()
    assert (
        unverified_parts(
            "Saturday had 10 anomalies, 3 more than a usual Saturday's 7 "
            "(43% more). Entrance camera had the most, with 7; Bag picked "
            "up was the most common type. At 14:08 a High anomaly; three "
            "are saved.",
            facts,
        )
        == []
    )


@pytest.mark.parametrize(
    "text, wrong",
    [
        ("Saturday had 11 anomalies.", ["11"]),
        ("The busiest hour started at 16:30.", ["16:30"]),
        ("Most anomalies were at the North Gate camera.", ["North"]),
        ("There were twelve anomalies.", ["twelve"]),
        ("That is 2.5 times more than usual.", ["2.5"]),
        # A name that starts a sentence or follows ":" or a dash.
        ("Parking had the most anomalies.", ["Parking"]),
        ("Busiest zone: Parking, with 7 anomalies.", ["Parking"]),
        (
            "A High anomaly at 14:08 in zone Gate — Intruder detected.",
            ["Intruder"],
        ),
        # A name in lowercase after "in zone" or "on camera".
        (
            "Most anomalies were in zone parking on camera lobby.",
            ["parking", "lobby"],
        ),
        # Numbers past twelve, and words that state a new number.
        ("Thirteen anomalies were recorded.", ["Thirteen"]),
        ("There were twenty-five anomalies.", ["twenty-five"]),
        ("That is twice as many as usual.", ["twice"]),
        ("Half of them were High.", ["Half"]),
        # Another day's date, and the day and year alone, are not
        # facts of the day.
        ("On 20 November 2026 there were 10.", ["20", "2026"]),
        ("On 21 October there were 10.", ["21"]),
        ("There were 21 anomalies.", ["21"]),
        ("In 2026 there were 10.", ["2026"]),
    ],
)
def test_u3_30_05_a_number_time_or_name_not_in_the_facts_is_found(text, wrong):
    assert unverified_parts(text, saturday_facts()) == wrong


def test_u3_30_05_plain_words_and_known_places_pass():
    assert (
        unverified_parts(
            "Most were on camera Entrance camera, and the zone Gate on "
            "Loading Bay had 3. During the busiest hours: 4 anomalies. "
            "Quiet in the morning; seen on camera at 14:08.",
            saturday_facts(),
        )
        == []
    )


def test_u3_30_05_a_type_title_in_plural_is_not_a_zone_name():
    """The words "by zone entries" name the type Zone entry."""
    entries = group(
        anomaly_type="entered_zone",
        anomaly_type_name="Zone entry",
        event_type_id=18,
        event_type="Zone entry",
    )
    facts = build_facts(day_window(SATURDAY, NOW), DayData(groups=[entries]))

    assert unverified_parts("All were caused by zone entries.", facts) == []
    # A zone that is not in the facts is still found, in plural too.
    assert unverified_parts("All were in zone docks.", facts) == ["docks"]


@pytest.mark.parametrize(
    "text",
    [
        "Between 14:00 and 15:00 there were 4 anomalies.",
        "Above the usual Saturday's 7: 10 anomalies.",
        "Below the busiest hour, the morning was calm.",
        "Unusual activity on camera Entrance camera, with 7.",
        "Following 13:36, Entrance camera had a Blurred image.",
        "Notably, 3 are saved; 1 of them has notes.",
        "Additionally, zone Gate on Loading Bay had 3.",
    ],
)
def test_u3_30_05_plain_sentence_starters_pass(text):
    assert unverified_parts(text, saturday_facts()) == []


@pytest.mark.parametrize(
    "text",
    [
        "Saturday 21 November 2026 saw 10 anomalies.",
        "On 21 November there were 10 anomalies.",
        "On the 21st of November, 10 anomalies.",
        "November 21, 2026 had 10 anomalies.",
        "On 21 Nov. there were 10 anomalies.",
        "On 2026-11-21 there were 10 anomalies.",
    ],
)
def test_u3_30_05_the_summarized_day_s_date_passes(text):
    assert unverified_parts(text, saturday_facts()) == []


def test_today_s_end_time_may_be_said():
    window = day_window(date(2026, 11, 22), NOW)
    facts = build_facts(window, DayData(earlier=[EarlierDay(9, True)]))
    assert unverified_parts("Quiet so far, until 14:16.", facts) == []


def test_the_ids_of_the_facts_are_not_numbers_of_the_day():
    # F1 … F9 exist, but 9 is no number of the day.
    assert unverified_parts("There were 9 anomalies.", saturday_facts()) == [
        "9"
    ]


def test_u3_30_05_a_reply_with_an_unknown_fact_is_not_shown():
    facts = saturday_facts()
    reply = DaySummaryReply(
        points=[
            SummaryPoint(text="Saturday had 10 anomalies.", fact="F1"),
            SummaryPoint(text="Gate had 30 of them.", fact="F5"),
        ]
    )
    with pytest.raises(DaySummaryError) as error:
        check_reply(reply, facts)
    assert error.value.message == UNVERIFIED_MESSAGE


def test_a_reply_longer_than_the_word_limit_is_not_shown():
    facts = saturday_facts()
    point = "Saturday had 10 anomalies, " + "and Gate had 3, " * 30
    assert len(point.split()) > MAX_WORDS
    reply = DaySummaryReply(points=[SummaryPoint(text=point, fact="F1")])
    with pytest.raises(DaySummaryError) as error:
        check_reply(reply, facts)
    assert error.value.message == TOO_LONG_MESSAGE


@pytest.mark.parametrize("word_count", [MAX_WORDS - 1, MAX_WORDS])
def test_a_reply_within_the_word_limit_is_unchanged(word_count):
    facts = saturday_facts()
    prefix = "Saturday had 10 anomalies."
    text = prefix + " quiet" * (word_count - len(prefix.split()))

    assert len(text.split()) == word_count

    reply = DaySummaryReply(points=[SummaryPoint(text=text, fact="F1")])

    assert check_reply(reply, facts) == [{"text": text, "filters": {}}]


def test_571_an_oversized_reply_drops_the_last_point():
    facts = saturday_facts()
    zone = next(f for f in facts.facts if f.filters.get("zone_id"))

    first = "Saturday had 10 anomalies."
    second = "Gate had 3 anomalies."
    last = "Quiet " + "activity " * (MAX_WORDS - 1)

    reply = DaySummaryReply(
        points=[
            SummaryPoint(text=first, fact="F1"),
            SummaryPoint(text=second, fact=zone.id),
            SummaryPoint(text=last, fact="F1"),
        ]
    )

    assert check_reply(reply, facts) == [
        {"text": first, "filters": {}},
        {"text": second, "filters": {"zone_id": str(GATE)}},
    ]


def test_571_multiple_points_are_removed_until_the_reply_fits():
    facts = saturday_facts()
    first = "Saturday had 10 anomalies."
    second = "Quiet " + "activity " * 59
    third = "Quiet " + "activity " * 59

    reply = DaySummaryReply(
        points=[
            SummaryPoint(text=first, fact="F1"),
            SummaryPoint(text=second, fact="F1"),
            SummaryPoint(text=third, fact="F1"),
            SummaryPoint(text=third, fact="F1"),
        ]
    )

    points = check_reply(reply, facts)

    assert points == [
        {"text": first, "filters": {}},
        {"text": second.strip(), "filters": {}},
    ]
    assert sum(len(p["text"].split()) for p in points) <= MAX_WORDS


def test_571_shortening_does_not_bypass_factual_validation():
    facts = saturday_facts()
    reply = DaySummaryReply(
        points=[
            SummaryPoint(text="Saturday had 10 anomalies.", fact="F1"),
            SummaryPoint(
                text="Gate had 999 anomalies. " + "quiet " * MAX_WORDS,
                fact="F1",
            ),
        ]
    )

    with pytest.raises(DaySummaryError) as error:
        check_reply(reply, facts)

    assert error.value.message == UNVERIFIED_MESSAGE


def test_u3_30_03_checked_points_link_to_their_fact():
    facts = saturday_facts()
    zone = next(f for f in facts.facts if f.filters.get("zone_id"))
    reply = DaySummaryReply(
        points=[
            SummaryPoint(text="  Saturday had  10 anomalies. ", fact="F1"),
            SummaryPoint(text="Gate had 3 of them.", fact=zone.id),
            SummaryPoint(text="Quiet in the morning.", fact="F99"),
        ]
    )
    assert check_reply(reply, facts) == [
        {"text": "Saturday had 10 anomalies.", "filters": {}},
        {"text": "Gate had 3 of them.", "filters": {"zone_id": str(GATE)}},
        {"text": "Quiet in the morning.", "filters": {}},
    ]


def test_571_summary_instructions_preserve_high_anomaly_counts():
    instructions = " ".join(SUMMARY_INSTRUCTIONS.split())

    assert 'facts that say "in all"' in instructions
    assert "without adding numbers together" in instructions
    assert "Keep different event types separate" in instructions
    assert "Only the most severe High anomalies are listed" in instructions
    assert "do not count the listed ones" in instructions


def test_651_summary_instructions_do_not_call_the_listed_high_ones_first():
    instructions = " ".join(SUMMARY_INSTRUCTIONS.split())

    assert "time and place of the listed High anomalies" in instructions
    assert "do not call any of them the first" in instructions
    assert "first occurrences" not in instructions
    assert "Only the first High anomalies" not in instructions


def test_571_summary_instructions_prioritise_the_word_limit():
    instructions = " ".join(SUMMARY_INSTRUCTIONS.split())

    assert "about 80 words" in instructions
    assert f"at most {MAX_WORDS} in all" in instructions
    assert "least important points come last" in instructions
    assert f"The {MAX_WORDS}-word limit takes precedence" in instructions


# --------------------------------------------------------- summarizer


class FakeAiClient:
    """An AI provider that answers with result or raises error."""

    def __init__(self, result=None, error=None, model="fake-haiku"):
        self.model = model
        self.ask = AsyncMock(
            return_value=AiReply(parsed=result, model=model)
            if result is not None
            else None,
            side_effect=error,
        )
        self.ask_with_image = AsyncMock()


class FakeRepo:
    def __init__(self, data=None):
        self.data = data or busy_saturday()
        self.asked = []
        self.saved = []

    async def get_day_data(self, start, end, earlier, high, health):
        self.asked.append((start, end, earlier, high, health))
        return self.data

    async def save_day_summary(self, day, summary, model):
        self.saved.append((day, summary, model))
        return datetime(2026, 11, 22, 13, 17, tzinfo=timezone.utc)


class Clock:
    def __init__(self):
        self.now = 1000.0

    def __call__(self):
        return self.now


GOOD_REPLY = DaySummaryReply(
    points=[
        SummaryPoint(
            text="Saturday had 10 anomalies, 3 more than usual.", fact="F1"
        )
    ]
)
SETTINGS = AiSettings(api_key="test-key")


def summarizer(ai, clock=None):
    return DaySummarizer(SETTINGS, ai, clock or Clock())


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.mark.anyio
async def test_u3_30_01_a_finished_day_is_summarized_and_stored():
    ai = FakeAiClient(GOOD_REPLY)
    repo = FakeRepo()

    summary = await summarizer(ai).summarize(repo, SATURDAY, NOW)

    assert summary.title == "Saturday 21 November 2026"
    assert not summary.so_far and summary.until is None
    assert summary.points == [
        {
            "text": "Saturday had 10 anomalies, 3 more than usual.",
            "filters": {},
        }
    ]
    assert summary.model == "fake-haiku"
    assert repo.saved == [(SATURDAY, summary.stored(), "fake-haiku")]
    assert summary.created_at == datetime(
        2026, 11, 22, 13, 17, tzinfo=timezone.utc
    )


@pytest.mark.anyio
async def test_571_an_oversized_summary_is_shortened_and_stored():
    facts = saturday_facts()
    zone = next(f for f in facts.facts if f.filters.get("zone_id"))

    ai = FakeAiClient(
        DaySummaryReply(
            points=[
                SummaryPoint(
                    text="Saturday had 10 anomalies.",
                    fact="F1",
                ),
                SummaryPoint(
                    text="Gate had 3 anomalies.",
                    fact=zone.id,
                ),
                SummaryPoint(
                    text="Quiet " + "activity " * (MAX_WORDS - 1),
                    fact="F1",
                ),
            ]
        )
    )
    repo = FakeRepo()
    days = summarizer(ai)

    summary = await days.summarize(repo, SATURDAY, NOW)

    assert summary.points == [
        {"text": "Saturday had 10 anomalies.", "filters": {}},
        {
            "text": "Gate had 3 anomalies.",
            "filters": {"zone_id": str(GATE)},
        },
    ]
    assert sum(len(p["text"].split()) for p in summary.points) <= MAX_WORDS

    assert repo.saved == [(SATURDAY, summary.stored(), "fake-haiku")]

    # The shortened summary is cached without another AI request.
    assert await days.summarize(repo, SATURDAY, NOW) is summary
    ai.ask.assert_awaited_once()


@pytest.mark.anyio
async def test_u3_30_07_only_the_facts_text_is_sent_without_an_image():
    ai = FakeAiClient(GOOD_REPLY)
    repo = FakeRepo()

    await summarizer(ai).summarize(repo, SATURDAY, NOW)

    ai.ask_with_image.assert_not_awaited()
    sent = ai.ask.await_args.kwargs["text"]
    facts = build_facts(day_window(SATURDAY, NOW), repo.data)
    assert sent == facts.text() + "\n\nSummarize this day."
    # The facts have counts, times and names, never ids or notes.
    assert str(ENTRANCE) not in sent
    assert "1 of them has notes" in sent


@pytest.mark.anyio
async def test_u3_30_04_today_is_not_stored_and_says_so_far():
    ai = FakeAiClient(
        DaySummaryReply(
            points=[SummaryPoint(text="Quiet so far until 14:16.", fact="F1")]
        )
    )
    repo = FakeRepo(DayData())

    summary = await summarizer(ai).summarize(repo, date(2026, 11, 22), NOW)

    assert summary.so_far and summary.until == "14:16"
    assert summary.quiet
    assert repo.saved == []
    start, end, *_ = repo.asked[0]
    assert end == NOW


@pytest.mark.anyio
async def test_u3_30_05_an_unverified_summary_is_not_stored():
    ai = FakeAiClient(
        DaySummaryReply(
            points=[SummaryPoint(text="Saturday had 99 anomalies.", fact="F1")]
        )
    )
    repo = FakeRepo()

    with pytest.raises(DaySummaryError) as error:
        await summarizer(ai).summarize(repo, SATURDAY, NOW)

    assert error.value.message == UNVERIFIED_MESSAGE
    assert error.value.status == 502
    assert repo.saved == []


@pytest.mark.anyio
async def test_a_day_is_summarized_at_most_once_a_minute():
    ai = FakeAiClient(GOOD_REPLY)
    clock = Clock()
    days = summarizer(ai, clock)
    repo = FakeRepo()

    first = await days.summarize(repo, SATURDAY, NOW)
    clock.now += MIN_INTERVAL - 1
    # Within the minute the latest summary comes back, unasked.
    assert await days.summarize(repo, SATURDAY, NOW) is first
    assert days.recent("2026-11-21") is first
    assert ai.ask.await_count == 1

    clock.now += 1
    await days.summarize(repo, SATURDAY, NOW)
    assert ai.ask.await_count == 2


@pytest.mark.anyio
async def test_after_a_failure_the_day_waits_out_the_minute():
    ai = FakeAiClient(error=AiError(AiErrorKind.BUSY))
    clock = Clock()
    days = summarizer(ai, clock)

    with pytest.raises(DaySummaryError) as busy:
        await days.summarize(FakeRepo(), SATURDAY, NOW)
    assert busy.value.status == 503

    clock.now += 20
    with pytest.raises(DaySummaryError) as wait:
        await days.summarize(FakeRepo(), SATURDAY, NOW)
    assert wait.value.status == 429
    assert "40 seconds" in wait.value.message
    assert ai.ask.await_count == 1


@pytest.mark.anyio
async def test_the_ai_errors_become_messages_for_the_user():
    ai = FakeAiClient(error=AiError(AiErrorKind.UNKNOWN_MODEL), model="x")

    with pytest.raises(DaySummaryError) as error:
        await summarizer(ai).summarize(FakeRepo(), SATURDAY, NOW)

    assert error.value.message == (
        "The AI model 'x' was not found. Check AI_SUMMARY_MODEL."
    )


@pytest.mark.anyio
async def test_u3_30_06_without_a_key_nothing_is_asked():
    days = DaySummarizer(AiSettings())
    assert not days.enabled
    with pytest.raises(DaySummaryError) as error:
        await days.summarize(FakeRepo(), SATURDAY, NOW)
    assert error.value.status == 503


def test_the_summary_model_comes_from_the_settings():
    days = DaySummarizer(
        AiSettings(api_key="test-key", summary_model="claude-sonnet-5-5")
    )
    assert days._get_client().model == "claude-sonnet-5-5"
    assert DaySummarizer(SETTINGS)._get_client().model == "claude-haiku-5-5"


# ----------------------------------------------------------- endpoints


class StoredRepo:
    def __init__(self, stored=None):
        self.stored = stored

    async def get_day_summary(self, day):
        return self.stored


def test_u3_30_06_without_ai_the_start_page_gets_available_false(
    monkeypatch,
):
    monkeypatch.setattr(main, "day_summarizer", DaySummarizer(AiSettings()))
    answer = client.get("/day-summary", params={"date": "2026-11-21"})
    assert answer.status_code == 200
    assert answer.json() == {"available": False, "summary": None}


def test_u3_30_01_a_stored_summary_is_returned_with_the_day(monkeypatch):
    monkeypatch.setattr(main, "day_summarizer", summarizer(FakeAiClient()))
    monkeypatch.setattr(
        main,
        "pg_repo",
        StoredRepo(
            {
                "summary": {
                    "date": "2026-11-21",
                    "title": "Saturday 21 November 2026",
                    "quiet": False,
                    "points": [{"text": "A point.", "filters": {}}],
                },
                "model": "claude-haiku-5-5",
                "created_at": datetime(
                    2026, 11, 22, 13, 17, tzinfo=timezone.utc
                ),
            }
        ),
    )

    answer = client.get("/day-summary", params={"date": "2026-11-21"})

    assert answer.json() == {
        "available": True,
        "summary": {
            "date": "2026-11-21",
            "title": "Saturday 21 November 2026",
            "so_far": False,
            "until": None,
            "quiet": False,
            "points": [{"text": "A point.", "filters": {}}],
            "model": "claude-haiku-5-5",
            "created_at": "2026-11-22T13:17:00Z",
        },
    }


def test_a_day_without_a_summary_has_none(monkeypatch):
    monkeypatch.setattr(main, "day_summarizer", summarizer(FakeAiClient()))
    monkeypatch.setattr(main, "pg_repo", StoredRepo())
    answer = client.get("/day-summary", params={"date": "2026-11-21"})
    assert answer.json() == {"available": True, "summary": None}


def test_u3_30_05_post_reports_why_there_is_no_summary(monkeypatch):
    class Failing:
        async def summarize(self, repo, day, now):
            raise DaySummaryError(UNVERIFIED_MESSAGE)

    monkeypatch.setattr(main, "day_summarizer", Failing())
    monkeypatch.setattr(main, "pg_repo", StoredRepo())

    answer = client.post("/day-summary", params={"date": "2026-11-21"})

    assert answer.status_code == 502
    assert answer.json() == {"detail": UNVERIFIED_MESSAGE}


def test_a_future_day_is_a_bad_request(monkeypatch):
    monkeypatch.setattr(main, "day_summarizer", summarizer(FakeAiClient()))
    monkeypatch.setattr(main, "pg_repo", StoredRepo())
    tomorrow = (datetime.now(TIME_ZONE) + timedelta(days=2)).date()
    answer = client.post("/day-summary", params={"date": str(tomorrow)})
    assert answer.status_code == 400


# ---------------------------------------------------------- PostgreSQL


@pytest.mark.anyio
async def test_u3_30_02_postgres_counts_a_day_and_stores_its_summary():
    """Count a day and store its summary on real tables, then roll
    back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.day_summaries') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000026 is not applied")
    transaction = connection.transaction()
    day = date(2031, 3, 4)  # a Tuesday no other data has
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Summary test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )

        async def anomaly(
            moment,
            score,
            kind="fast_movement",
            event_type=7,
            method="percentile",
        ):
            event = await connection.fetchval(
                "INSERT INTO events (event_type_id, camera_id, channel_id,"
                " start_time, end_time, is_anomaly)"
                " VALUES ($3, $1, '1', $2, $2, true) RETURNING event_id",
                camera,
                moment,
                event_type,
            )
            return await connection.fetchval(
                "INSERT INTO anomalies (event_id, anomaly_type,"
                " observed_value, score, score_method, rule_version,"
                " explanation, detected_at)"
                " VALUES ($1, $2, 1, $3, $5, 'v1', 'test', $4)"
                " RETURNING anomaly_id",
                event,
                kind,
                score,
                moment,
                method,
            )

        high = await anomaly(at(day, 9, 5), 1.2)
        low = await anomaly(at(day, 9, 40), 0.6)
        await anomaly(at(day, 23, 59), 0.8)
        await anomaly(at(day + timedelta(days=1), 0, 0), 1.0)  # next day
        await anomaly(at(day - timedelta(weeks=1), 12), 0.9)  # usual day
        # Boolean events (score 1) have their event type's default
        # severity: a possible fall is high, a bag picked up low.
        await anomaly(at(day, 10), 1.0, "possible_fall", 22, "rule_trigger")
        await anomaly(at(day, 10, 30), 1.0, "bag_picked_up", 6, "rule_trigger")
        await connection.execute(
            "INSERT INTO saved_anomalies (anomaly_id) VALUES ($1), ($2)",
            high,
            low,
        )
        await connection.execute(
            "INSERT INTO anomaly_comments (anomaly_id, comment_text)"
            " VALUES ($1, 'A note that is never sent')",
            high,
        )

        # A saved normal event of the day is counted apart; one of
        # the next day, an unsaved one and an event with an anomaly are
        # not.
        async def normal_event(moment):
            return await connection.fetchval(
                "INSERT INTO events (event_type_id, camera_id, channel_id,"
                " start_time, end_time) VALUES (7, $1, '1', $2, $2)"
                " RETURNING event_id",
                camera,
                moment,
            )

        await connection.execute(
            "INSERT INTO saved_events (event_id) VALUES ($1), ($2)",
            await normal_event(at(day, 11)),
            await normal_event(at(day + timedelta(days=1), 0, 0)),
        )
        await normal_event(at(day, 12))
        await connection.execute(
            "INSERT INTO saved_events (event_id)"
            " SELECT event_id FROM anomalies WHERE anomaly_id = $1",
            high,
        )
        await connection.execute(
            "INSERT INTO camera_health_periods (camera_id, health_type,"
            " started_at, ended_at) VALUES ($1, 'blur', $2, $3)",
            camera,
            at(day, 8),
            at(day, 8, 30),
        )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        repo = PostgresRepo(OneConnection())
        now = datetime(2031, 3, 10, tzinfo=timezone.utc)
        window = day_window(day, now)
        data = await repo.get_day_data(
            window.start, window.end, earlier_windows(window), 3, 5
        )
        assert sum(g.count for g in data.groups) == 5
        assert sum(g.count for g in data.groups if g.hour == 9) == 2
        assert sorted(
            (g.anomaly_type, g.severity) for g in data.groups if g.hour == 10
        ) == [("bag_picked_up", "low"), ("possible_fall", "high")]
        assert sum(g.count for g in data.groups if g.saved) == 2
        assert sum(g.count for g in data.groups if g.has_notes) == 1
        assert [h.detected_at for h in data.high] == [
            at(day, 9, 5),
            at(day, 10),
        ]
        assert [(p.health_type, p.camera_name) for p in data.health] == [
            ("blur", "Summary test")
        ]
        assert data.earlier[0] == EarlierDay(count=1, ran=True)
        assert data.saved_events == 1
        facts = build_facts(window, data)
        assert "A note" not in facts.text()

        assert await repo.get_day_summary(day) is None
        first = await repo.save_day_summary(day, {"points": [1]}, "model-a")
        await repo.save_day_summary(day, {"points": [2]}, "model-b")
        stored = await repo.get_day_summary(day)
        assert stored["summary"] == {"points": [2]}
        assert stored["model"] == "model-b"
        assert stored["created_at"] >= first
    finally:
        await transaction.rollback()
        await connection.close()


@pytest.mark.anyio
async def test_u3_30_02_postgres_lists_the_most_severe_high_anomalies():
    """The day's High anomalies with the highest score, not the
    first ones, on real tables, then roll back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    transaction = connection.transaction()
    day = date(2031, 3, 11)  # a Tuesday no other data has
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Severe test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        for moment, score in [
            (at(day, 8, 40), 1.05),
            (at(day, 9, 12), 1.1),
            (at(day, 14, 8), 2.4),
            (at(day, 16, 30), 1.5),
        ]:
            event = await connection.fetchval(
                "INSERT INTO events (event_type_id, camera_id, channel_id,"
                " start_time, end_time, is_anomaly)"
                " VALUES (7, $1, '1', $2, $2, true) RETURNING event_id",
                camera,
                moment,
            )
            await connection.execute(
                "INSERT INTO anomalies (event_id, anomaly_type,"
                " observed_value, score, score_method, rule_version,"
                " explanation, detected_at)"
                " VALUES ($1, 'fast_movement', 1, $2, 'percentile', 'v1',"
                " 'test', $3)",
                event,
                score,
                moment,
            )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

        repo = PostgresRepo(OneConnection())
        window = day_window(day, datetime(2031, 3, 20, tzinfo=timezone.utc))
        data = await repo.get_day_data(window.start, window.end, [], 3, 5)

        # The highest score first; the earliest, 08:40, is left out.
        assert [h.detected_at for h in data.high] == [
            at(day, 14, 8),
            at(day, 16, 30),
            at(day, 9, 12),
        ]
        listed = [
            fact.text
            for fact in build_facts(window, data).facts
            if fact.text.startswith("High anomaly at")
        ]
        assert [text[:22] for text in listed] == [
            "High anomaly at 09:12,",
            "High anomaly at 14:08,",
            "High anomaly at 16:30,",
        ]
    finally:
        await transaction.rollback()
        await connection.close()


def test_an_anomaly_type_that_is_an_event_type_uses_its_title():
    """Tailgating is named Possible tailgating, not Tailgating."""
    tailgating = dict(
        anomaly_type="tailgating",
        anomaly_type_name="Possible tailgating",
        event_type_id=23,
        event_type="Possible tailgating",
    )
    data = DayData(
        groups=[group(**tailgating)],
        high=[
            HighAnomaly(
                detected_at=at(SATURDAY, 14, 8),
                camera_id=ENTRANCE,
                camera_name="Entrance camera",
                zone_id=None,
                zone_name=None,
                object_type="human",
                **tailgating,
            )
        ],
        health=[],
        earlier=[],
    )

    text = build_facts(day_window(SATURDAY, NOW), data).text()

    assert "Type Possible tailgating: 1 of the day's anomalies." in text
    assert (
        "High anomaly at 14:08, among the most severe of the day: "
        "Possible tailgating (Human" in text
    )
    assert "Tailgating" not in text
