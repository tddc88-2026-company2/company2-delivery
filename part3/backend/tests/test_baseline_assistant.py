"""Tests for threshold changes and questions in plain language (T3-29).

The AI is replaced by a fake client and the database by a fake
repository, so no test calls the network or needs an API key. The last
test reads the facts of the answers from PostgreSQL when
TEST_POSTGRES_DSN is set, and rolls back.
"""

import json
import os
from datetime import datetime, timedelta, timezone
from unittest.mock import AsyncMock
from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from config import AiSettings
from domain.baseline_answers import (
    EXAMPLES,
    changes_answer,
    learned_answer,
    times_answer,
    flagged_answer,
    threshold_answer,
    usual_answer,
)
from domain.baseline_selector import BaselineSelector
from domain.rule_text import measure_text, rule_sentence, scope_text
from domain.threshold_rules import (
    ThresholdChangeError,
    ThresholdPreview,
)
from repositories.postgres_repo import PostgresRepo
from services.ai import AiError, AiErrorKind, AiReply
from services.baseline_assistant import (
    CHOICES,
    INSTRUCTIONS,
    MAX_REMOVED,
    AssistantError,
    BaselineAssistant,
    Catalogue,
    Clarify,
    Interpretation,
    Resolved,
    change_of,
    resolve,
)
from tests.test_postgres_repo import DURATION_STATS

client = TestClient(main.app)

CAM1 = "00000000-0000-0000-0000-0000000000c2"
CAM2 = "00000000-0000-0000-0000-0000000000c1"
PARKING1 = "00000000-0000-0000-0000-0000000000a1"
PARKING2 = "00000000-0000-0000-0000-0000000000a2"
LANE = "00000000-0000-0000-0000-0000000000a3"

OPTIONS = {
    "cameras": [
        {"id": CAM1, "name": "Camera 1", "location": "Entrance"},
        {"id": CAM2, "name": "Camera 2", "location": "Office"},
    ],
    "zones": [
        {
            "id": PARKING1,
            "name": "Parking",
            "camera_id": CAM1,
            "camera_name": "Camera 1",
        },
        {
            "id": PARKING2,
            "name": "Parking",
            "camera_id": CAM2,
            "camera_name": "Camera 2",
        },
        {
            "id": LANE,
            "name": "Car lane",
            "camera_id": CAM1,
            "camera_name": "Camera 1",
        },
    ],
    "event_types": [
        {
            "id": 1,
            "name": "Loitering",
            "is_boolean": False,
            "unit": "seconds",
            "limit_without_baseline": True,
        },
        {
            "id": 7,
            "name": "Fast movement",
            "is_boolean": False,
            "unit": "normalised_image_units_per_s",
            "limit_without_baseline": True,
        },
        {
            "id": 18,
            "name": "Zone entry",
            "is_boolean": True,
            "default_severity": "low",
        },
        {
            "id": 22,
            "name": "Possible fall",
            "is_boolean": True,
            "default_severity": "high",
        },
    ],
    "object_types": ["bag", "car", "human"],
}
CATALOGUE = Catalogue.from_options(OPTIONS)


def interpretation(**fields):
    return Interpretation(**{"kind": "change", **fields})


# ---------------------------------------------------------- rule words


def test_u3_29_06_a_rule_reads_as_one_sentence():
    assert rule_sentence(
        event_type="Loitering",
        is_boolean=False,
        mode="value",
        value=180,
        unit="seconds",
        object_type="human",
        camera_name="Camera 1",
        zone_name="Parking",
        has_camera=True,
        weekdays=[1, 2, 3, 4, 5],
        slot_from=20,
        slot_to=25,
    ) == (
        "Flag Loitering above 3 min for people in Parking on Camera 1 "
        "on weekdays between 10:00 and 13:00."
    )
    assert (
        rule_sentence(
            event_type="Zone entry",
            is_boolean=True,
            mode="ignore",
            outside_zones=True,
            weekdays=[6, 7],
        )
        == "Don't flag Zone entry outside zones on weekends."
    )
    # A Flag rule says its severity.
    assert (
        rule_sentence(
            event_type="Bag handover",
            is_boolean=True,
            mode="flag",
            slot_from=0,
            slot_to=11,
            severity="medium",
        )
        == "Flag Bag handover as medium severity between 00:00 and 06:00."
    )
    # And says when that severity is the event type's default.
    flag_fall = {
        "event_type": "Possible fall",
        "is_boolean": True,
        "mode": "flag",
        "camera_name": "Entrance",
        "has_camera": True,
        "default_severity": "high",
    }
    assert (
        rule_sentence(**flag_fall, severity="high")
        == "Flag Possible fall as high severity (the default) on Entrance."
    )
    assert (
        rule_sentence(**flag_fall, severity="medium")
        == "Flag Possible fall as medium severity on Entrance."
    )
    assert (
        rule_sentence(event_type="Fast movement", is_boolean=False, mode="p99")
        == "Flag Fast movement above each baseline's P99 everywhere."
    )
    assert (
        scope_text(
            object_type=None,
            camera_name=None,
            zone_name=None,
            outside_zones=False,
            has_camera=False,
            weekdays=[1, 5],
            slot_from=None,
            slot_to=None,
        )
        == "on Mondays and Fridays"
    )
    assert measure_text(130, "seconds") == "2 min 10 s"
    assert measure_text(0.3, "normalised_image_units_per_s") == (
        "0.3 image units/s"
    )


@pytest.mark.parametrize(
    ("camera_name", "camera_id", "where"),
    [
        ("Camera 2", CAM2, "on Camera 2"),
        # Without a name, the end of the UUID tells cameras apart, as
        # cameraName() in the dashboard's format.js shows it.
        (None, CAM2, "on Camera …00c1"),
        (None, UUID(CAM1), "on Camera …00c2"),
        ("", CAM2, "on Camera …00c1"),
        (None, None, "on a camera"),
    ],
)
def test_u3_29_06_a_camera_without_a_name_reads_as_its_uuid_end(
    camera_name, camera_id, where
):
    sentence = rule_sentence(
        event_type="Posture change",
        is_boolean=True,
        mode="ignore",
        camera_name=camera_name,
        camera_id=camera_id,
        has_camera=True,
    )

    assert sentence == f"Don't flag Posture change {where}."


def test_u3_29_06_zone_count_rules_read_in_objects():
    assert (
        rule_sentence(
            event_type="Zone occupancy",
            is_boolean=False,
            mode="value",
            value=5,
            unit="objects",
        )
        == "Flag Zone occupancy above 5 objects everywhere."
    )
    assert measure_text(3, "objects_per_20s_window") == (
        "3 objects within 20 s"
    )


# ------------------------------------------------------------ matching


def test_u3_29_01_names_are_matched_to_one_of_each():
    result = resolve(
        interpretation(
            camera="camera 1",
            zone="Parking",
            event_type="loitering",
            object_type="people",
            weekdays=[1, 2, 3, 4, 5],
            time_from="10:00",
            time_to="13:00",
        ),
        CATALOGUE,
    )
    assert isinstance(result, Resolved)
    assert result.selector == BaselineSelector(
        camera_id=UUID(CAM1),
        zone_id=UUID(PARKING1),
        weekdays=[1, 2, 3, 4, 5],
        slot_from=20,
        slot_to=25,
        event_type_id=1,
        object_type="human",
    )
    # A zone without a camera brings its camera.
    lane = resolve(interpretation(zone="Car lane"), CATALOGUE)
    assert lane.selector.camera_id == UUID(CAM1)
    outside = resolve(interpretation(zone="outside zones"), CATALOGUE)
    assert outside.selector.outside_zones


def test_u3_29_01_a_camera_without_a_name_is_named_by_its_uuid_end():
    # The repository returns no name for an unnamed camera, also for
    # Part 2's placeholder "Camera <uuid>".
    options = {
        "cameras": [{"id": CAM2, "name": None, "location": "Staging"}],
        "zones": [
            {
                "id": PARKING2,
                "name": "Parking",
                "camera_id": CAM2,
                "camera_name": None,
            }
        ],
    }

    catalogue = Catalogue.from_options(options)
    result = resolve(
        interpretation(camera="Camera …00c1", zone="Parking"), catalogue
    )

    assert "- Camera …00c1 (at Staging)" in catalogue.text()
    assert "- Parking (camera Camera …00c1)" in catalogue.text()
    assert isinstance(result, Resolved)
    assert result.selector.camera_id == UUID(CAM2)
    assert result.selector.zone_id == UUID(PARKING2)
    # The options themselves are left as the API returns them.
    assert options["cameras"][0]["name"] is None


@pytest.mark.parametrize(
    "fields, message, options",
    [
        (
            {"zone": "Parking"},
            "There are several zones called “Parking”. Which one?",
            ["Parking on Camera 1", "Parking on Camera 2"],
        ),
        (
            {"camera": "Camera 9"},
            "There is no camera called “Camera 9”. Which one do you mean?",
            ["Camera 1 (Entrance)", "Camera 2 (Office)"],
        ),
        (
            {"event_type": "Running"},
            "There is no event type called “Running”. Which one do you mean?",
            ["Loitering", "Fast movement", "Zone entry", "Possible fall"],
        ),
        (
            {"object_type": "dogs"},
            "There is no object class “dogs”. Which one?",
            ["bag", "car", "human"],
        ),
    ],
)
def test_u3_29_04_an_unclear_name_gets_a_question_back(
    fields, message, options
):
    result = resolve(interpretation(**fields), CATALOGUE)
    assert isinstance(result, Clarify)
    assert result.message == message
    assert result.options == options


def test_u3_29_04_a_time_past_midnight_is_asked_about():
    result = resolve(
        interpretation(time_from="22:00", time_to="06:00"), CATALOGUE
    )
    assert isinstance(result, Clarify)
    assert "cannot run past midnight" in result.message


def change_for(**fields):
    reply = interpretation(**fields)
    return change_of(reply, resolve(reply, CATALOGUE))


def test_u3_29_02_a_change_is_marked_as_made_with_ai():
    change = change_for(
        event_type="Loitering", mode="value", value=3, value_unit="minutes"
    )
    assert change.value == 180
    assert change.source == "ai"
    assert change.mode == "value"


@pytest.mark.parametrize(
    "fields, text",
    [
        ({"mode": "p99"}, "Which event type"),
        (
            {
                "event_type": "Fast movement",
                "mode": "value",
                "value": 20,
                "value_unit": "km/h",
            },
            "measured in image units per second",
        ),
        (
            {
                "event_type": "Loitering",
                "mode": "value",
                "value": 3,
                "value_unit": "degrees",
            },
            "measured in seconds, minutes or hours",
        ),
        (
            {"event_type": "Zone entry", "mode": "value", "value": 3},
            "flagged or not",
        ),
        (
            {"event_type": "Loitering", "mode": "ignore"},
            "not turned on or off",
        ),
        # A severity only goes with Flag on a boolean event type.
        (
            {"event_type": "Zone entry", "mode": "ignore", "severity": "high"},
            "Only a flagged Zone entry has a severity",
        ),
        (
            {
                "event_type": "Zone entry",
                "mode": "default",
                "severity": "high",
            },
            "Only a flagged Zone entry has a severity",
        ),
        (
            {"event_type": "Loitering", "mode": "p99", "severity": "medium"},
            "so it cannot be set",
        ),
    ],
)
def test_u3_29_04_a_change_that_does_not_fit_is_asked_about(fields, text):
    result = change_for(**fields)
    assert isinstance(result, Clarify)
    assert text in result.message


def test_u3_29_04_a_severity_without_flag_offers_to_flag_with_it():
    """The only option keeps the severity, and is not "Don't flag
    it", which would get the same question again."""
    result = change_for(
        event_type="Zone entry", mode="ignore", severity="high"
    )
    assert result.options == ["Flag it as high severity"]


# ------------------------------------------------------------- answers

FACTS = {
    "total": 96,
    "defaults": 90,
    "ignored": 0,
    "own_limit": 6,
    "percentile": 0,
    "default_p95": 90,
    "default_p99": 0,
    "p95": 0.21,
    "p99": 0.42,
    "default_threshold": 0.2,
    "rate": None,
    "units": ["normalised_image_units_per_s"],
}


def test_u3_29_05_answers_read_naturally_from_the_facts():
    assert threshold_answer(
        "Fast movement", "for people on Thursdays", False, FACTS, 1
    ) == [
        "Mostly the default for Fast movement for people on Thursdays: on "
        "90 of 96 baselines it is flagged above their P95, usually around "
        "0.2 image units/s.",
        "The rest follow your rules:",
    ]
    assert threshold_answer(
        "Fast movement", "", False, {**FACTS, "defaults": 96}, 0
    ) == [
        "The default applies to Fast movement: it is flagged above each "
        "baseline's P95, usually around 0.2 image units/s."
    ]
    assert usual_answer("Fast movement", "on Camera 2", False, FACTS) == [
        "For Fast movement on Camera 2, values are usually under "
        "0.21 image units/s.",
        "Only about 1 in 100 goes past 0.42 image units/s.",
    ]
    boolean = {**FACTS, "ignored": 96}
    assert flagged_answer("Zone entry", "on weekends", True, boolean, 1) == [
        "No, Zone entry is not flagged on weekends; it is turned off.",
        "By:",
    ]
    assert flagged_answer(
        "Zone entry", "", True, {**FACTS, "ignored": 0}, 0
    ) == ["Yes, Zone entry is flagged: every event counts."]
    assert threshold_answer(
        "Loitering", "in Car lane", False, {"total": 0}, 0
    ) == [
        "Nothing has been learned for Loitering in Car lane yet, so "
        "nothing is flagged there unless you set your own limit."
    ]
    assert changes_answer("on Camera 1", 0) == [
        "No rules on Camera 1: everything uses the default."
    ]
    assert changes_answer("", 1, "ai") == ["One rule was made with AI:"]
    assert changes_answer("on Camera 1", 3, "user") == [
        "3 rules on Camera 1 were made by hand:"
    ]


# ----------------------------------------------------------- assistant


class FakeAi:
    def __init__(self, reply=None, error=None):
        self.model = "fake-sonnet"
        self.ask = AsyncMock(
            return_value=AiReply(parsed=reply, model="fake-sonnet"),
            side_effect=error,
        )
        self.ask_with_image = AsyncMock()


class FakeRepo:
    def __init__(
        self, preview=None, facts=None, rules=(), history=None, times=()
    ):
        self.preview = preview or ThresholdPreview(
            baselines=12, replaced_rules=1, is_boolean=False
        )
        self.facts = facts or FACTS
        self.rules = list(rules)
        self.previewed = []
        self.saved = []
        self.history = history or {"total": 0}
        self.times = list(times)
        self.rule_kinds = {}

    async def get_baseline_filter_options(self):
        return OPTIONS

    async def preview_threshold_change(self, change):
        self.previewed.append(change)
        if isinstance(self.preview, Exception):
            raise self.preview
        return self.preview

    async def save_threshold_change(self, change):
        self.saved.append(change)

    async def get_baseline_facts(self, selector):
        return self.facts

    async def get_baseline_history(self, selector):
        return self.history

    async def get_baseline_times(self, selector, highest=True, limit=3):
        self.highest = highest
        return self.times

    async def get_threshold_rules(
        self, selector=None, limit=20, offset=0, **kinds
    ):
        self.rule_kinds = kinds
        return self.rules[:limit]

    async def count_threshold_rules(self, selector=None, **kinds):
        class Count:
            total = len(self.rules)
            all = len(self.rules)

        return Count()


def assistant(reply=None, error=None):
    return BaselineAssistant(
        AiSettings(api_key="test-key"), FakeAi(reply, error)
    )


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.mark.anyio
async def test_u3_29_01_a_change_is_proposed_and_not_saved():
    repo = FakeRepo()
    reply = interpretation(
        event_type="Loitering",
        zone="Car lane",
        mode="value",
        value=3,
        value_unit="minutes",
    )

    result = await assistant(reply).handle(repo, "flag loitering above 3 min")

    assert result.kind == "proposal"
    assert result.sentences == [
        "Flag Loitering above 3 min in Car lane on Camera 1.",
        "It covers 12 baselines now, and every other time and zone in it, "
        "also before a baseline is learned there. It replaces 1 earlier "
        "rule.",
    ]
    assert (result.mode, result.value, result.baselines) == ("value", 180, 12)
    assert result.selector.zone_id == UUID(LANE)
    assert repo.saved == []
    assert repo.previewed[0].source == "ai"


@pytest.mark.anyio
async def test_u3_29_01_a_flag_proposal_names_its_severity():
    """A Flag proposal says the severity it results in and saves
    it, the event type's default when the text names none."""
    reply = interpretation(
        event_type="Zone entry",
        mode="flag",
        severity="medium",
        time_from="00:00",
        time_to="06:00",
    )
    result = await assistant(reply).handle(FakeRepo(), "flag as medium")
    assert result.sentences[0] == (
        "Flag Zone entry as medium severity between 00:00 and 06:00."
    )
    assert (result.mode, result.severity) == ("flag", "medium")

    # The event type's own default, high for a possible fall, not the
    # low that applies to an event type without one.
    repo = FakeRepo()
    reply = interpretation(event_type="Possible fall", mode="flag")
    result = await assistant(reply).handle(repo, "flag possible falls")
    assert result.sentences[0] == (
        "Flag Possible fall as high severity (the default) everywhere."
    )
    assert result.severity == "high"
    assert repo.previewed[0].severity == "high"


@pytest.mark.anyio
async def test_u3_29_04_a_refused_change_becomes_a_question_back():
    repo = FakeRepo(
        preview=ThresholdChangeError("P95 and P99 need a learned baseline")
    )
    result = await assistant(
        interpretation(event_type="Loitering", mode="p95")
    ).handle(repo, "use p95 for loitering")
    assert result.kind == "clarify"
    assert result.sentences == ["P95 and P99 need a learned baseline."]


@pytest.mark.anyio
async def test_u3_29_05_a_question_is_answered_with_its_rules():
    repo = FakeRepo(
        rules=[
            type(
                "Rule",
                (),
                {
                    "description": "Flag Fast movement above "
                    "0.3 image units/s on Camera 1."
                },
            )()
        ]
    )
    reply = Interpretation(
        kind="question",
        question="threshold",
        event_type="Fast movement",
        object_type="human",
        weekdays=[4],
    )

    result = await assistant(reply).handle(repo, "which threshold?")

    assert result.kind == "answer"
    assert result.sentences[0].startswith(
        "Mostly the default for Fast movement for people on Thursdays"
    )
    assert result.items == [
        "Flag Fast movement above 0.3 image units/s on Camera 1."
    ]
    assert result.based_on == 96


@pytest.mark.anyio
async def test_u3_29_04_an_unclear_text_gets_the_ais_question():
    reply = Interpretation(
        kind="unclear", clarification="Which event type do you mean?"
    )
    result = await assistant(reply).handle(FakeRepo(), "make it stricter")
    assert result.kind == "clarify"
    assert result.sentences == [
        "Which event type do you mean?",
        "You can write, for example:",
    ]
    assert result.items == list(EXAMPLES)
    # When the AI knows what it is about, its question is enough.
    reply = Interpretation(
        kind="unclear",
        event_type="Fast movement",
        clarification="Fast movement is in image units per second.",
    )
    result = await assistant(reply).handle(FakeRepo(), "above 20 km/h")
    assert result.sentences == ["Fast movement is in image units per second."]
    assert result.items == []


@pytest.mark.anyio
async def test_u3_29_08_only_the_text_and_names_are_sent():
    ai = FakeAi(Interpretation(kind="unclear"))
    await BaselineAssistant(AiSettings(api_key="k"), ai).handle(
        FakeRepo(), "flag loitering"
    )
    sent = ai.ask.await_args.kwargs
    assert sent["system"] == INSTRUCTIONS
    assert sent["text"] == (
        CATALOGUE.text() + "\n\nThe operator wrote:\nflag loitering"
    )
    # Names only: no ids, values or anomalies.
    for secret in (CAM1, PARKING1, "0.21", "anomal"):
        assert secret not in sent["text"]
    ai.ask_with_image.assert_not_awaited()


@pytest.mark.anyio
async def test_the_ai_errors_become_messages():
    with pytest.raises(AssistantError) as error:
        await assistant(error=AiError(AiErrorKind.BUSY)).handle(
            FakeRepo(), "flag loitering"
        )
    assert error.value.status == 503


def test_the_balanced_model_is_the_default():
    plain = BaselineAssistant(AiSettings(api_key="k"))
    assert plain._get_client().model == "claude-sonnet-5-5"
    chosen = BaselineAssistant(
        AiSettings(api_key="k", baseline_model="claude-haiku-5-5")
    )
    assert chosen._get_client().model == "claude-haiku-5-5"


# ----------------------------------------------------------- endpoints


def test_u3_29_07_without_ai_the_field_is_hidden(monkeypatch):
    monkeypatch.setattr(
        main, "baseline_assistant", BaselineAssistant(AiSettings())
    )
    assert client.get("/baselines/assistant").json() == {"available": False}
    monkeypatch.setattr(main, "pg_repo", FakeRepo())
    answer = client.post("/baselines/assistant", json={"text": "hi"})
    assert answer.status_code == 503


def test_u3_29_01_post_returns_the_proposal(monkeypatch):
    monkeypatch.setattr(
        main,
        "baseline_assistant",
        assistant(interpretation(event_type="Zone entry", mode="ignore")),
    )
    monkeypatch.setattr(main, "pg_repo", FakeRepo())

    answer = client.post(
        "/baselines/assistant", json={"text": "don't flag zone entries"}
    )

    assert answer.status_code == 200
    body = answer.json()
    assert body["kind"] == "proposal"
    assert body["sentences"][0] == "Don't flag Zone entry everywhere."
    assert body["mode"] == "ignore"
    assert body["selector"]["event_type_id"] == 18


def test_u3_29_02_a_confirmed_proposal_is_saved_as_ai(monkeypatch):
    saved = []

    class SavingRepo:
        async def save_threshold_change(self, change):
            saved.append(change)
            return {
                "baselines": 0,
                "replaced_rules": 0,
                "is_boolean": True,
                "override_id": str(UUID(int=5)),
            }

    monkeypatch.setattr(main, "pg_repo", SavingRepo())
    answer = client.post(
        "/threshold-overrides",
        json={
            "selector": {"event_type_id": 18},
            "mode": "ignore",
            "source": "ai",
        },
    )
    assert answer.status_code == 201
    assert saved[0].source == "ai"


# ---------------------------------------------------------- PostgreSQL


@pytest.mark.anyio
async def test_u3_29_05_postgres_counts_the_facts_of_an_answer():
    """The facts of an answer on real tables, rolled back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Facts test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        for slot, p95 in ((30, 20.0), (31, 40.0)):
            await connection.execute(
                "INSERT INTO baselines (camera_id, channel_id, object_type,"
                " event_type_id, metric_name, unit, weekday, time_slot,"
                " training_start, training_end, sample_count, statistics,"
                " calculation_version, valid_from, default_threshold)"
                " VALUES ($1, '1', 'human', 1, 'stationary_duration',"
                " 'seconds', 4, $2, now() - interval '30 days', now(),"
                " 10, $3, 'v1', now() - interval '1 day', $4)",
                camera,
                slot,
                json.dumps({**DURATION_STATS, "p95": p95, "p99": p95 * 2}),
                p95 * 2,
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
        facts = await repo.get_baseline_facts(
            BaselineSelector(camera_id=camera, event_type_id=1)
        )
        assert facts["total"] == 2
        assert facts["defaults"] == 2
        assert facts["default_p99"] == 2
        assert facts["p95"] == 30.0
        assert facts["default_threshold"] == 60.0
        assert facts["units"] == ["seconds"]
        selector = BaselineSelector(camera_id=camera, event_type_id=1)
        history = await repo.get_baseline_history(selector)
        assert history["total"] == 2 and history["demo"] == 0
        assert history["computed_at"] is not None
        times = await repo.get_baseline_times(selector, highest=True)
        assert [(t["weekday"], t["time_slot"]) for t in times] == [
            (4, 31),
            (4, 30),
        ]
        assert [t["baselines"] for t in times] == [2, 2]
        lowest = await repo.get_baseline_times(selector, highest=False)
        assert lowest[0]["time_slot"] == 30

        # Removing "the rules made with AI on this camera" takes only
        # those wholly inside it, not a rule for every camera.
        from domain.threshold_rules import ThresholdChange

        mine = await repo.save_threshold_change(
            ThresholdChange(
                selector=selector, mode="value", value=50, source="ai"
            )
        )
        await repo.save_threshold_change(
            ThresholdChange(
                selector=BaselineSelector(event_type_id=7),
                mode="value",
                value=0.5,
                source="ai",
            )
        )
        inside = await repo.get_threshold_rules(
            BaselineSelector(camera_id=camera), inside=True, source="ai"
        )
        assert [r.override_id for r in inside] == [mine.override_id]
        assert not await repo.get_threshold_rules(
            BaselineSelector(camera_id=camera), inside=True, source="manual"
        )
        assert threshold_answer(
            "Loitering", "on Facts test", False, facts, 0
        ) == [
            "The default applies to Loitering on Facts test: it is flagged "
            "above each baseline's P99, usually around 1 min."
        ]
    finally:
        await transaction.rollback()
        await connection.close()


# ------------------------------------------ learned, times, remove

NOW = datetime(2026, 11, 23, 12, tzinfo=timezone.utc)


def test_u3_29_05_whether_something_is_learned_and_when():
    history = {
        "total": 48,
        "computed_at": NOW - timedelta(days=3),
        "training_start": NOW - timedelta(days=60),
        "training_end": NOW - timedelta(days=4),
        "samples": 12.0,
        "demo": 0,
    }
    assert learned_answer("Loitering", "on Camera 1", history, NOW) == [
        "Yes, there are 48 baselines for Loitering on Camera 1, last "
        "calculated 3 days ago.",
        "They are learned from about 8 weeks of history, typically 12 "
        "observations each.",
        "The next calculation is due in 12 days.",
    ]
    assert learned_answer("", "in Car lane", {"total": 0}, NOW) == [
        "No, nothing has been learned in Car lane yet. "
        "Baselines are calculated every 14 days from the history the "
        "system has."
    ]
    # Demo baselines have no observations; that is not said.
    assert learned_answer(
        "", "on Camera 1", {**history, "samples": 0.0, "demo": 40}, NOW
    )[1:3] == [
        "They are learned from about 8 weeks of history.",
        "40 of them are demo baselines, made because there was too "
        "little history.",
    ]


def test_u3_29_05_when_values_are_highest_or_lowest():
    rows = [
        {
            "weekday": 5,
            "time_slot": 34,
            "value": 0.8,
            "unit": "events_per_30min",
        },
        {
            "weekday": 1,
            "time_slot": 16,
            "value": 0.5,
            "unit": "events_per_30min",
        },
    ]
    sentences, items = times_answer(
        "Bag picked up", "on Camera 2", rows, True, True
    )
    assert sentences == ["Bag picked up on Camera 2 usually happens most on:"]
    assert items == [
        "Fridays 17:00–17:30: usually up to 0.8 per half hour",
        "Mondays 08:00–08:30: usually up to 0.5 per half hour",
    ]
    sentences, _ = times_answer("Loitering", "", rows[:1], False, False)
    assert sentences == ["Loitering usually has its lowest values on:"]


@pytest.mark.anyio
async def test_u3_29_05_learned_and_times_questions_are_answered():
    repo = FakeRepo(
        history={"total": 2, "computed_at": None},
        times=[
            {
                "weekday": 2,
                "time_slot": 20,
                "value": 40.0,
                "unit": "seconds",
                "baselines": 6,
            }
        ],
    )
    learned = await assistant(
        Interpretation(kind="question", question="learned", camera="Camera 1")
    ).handle(repo, "has camera 1 been learned?")
    assert learned.sentences[0].startswith(
        "Yes, there are 2 baselines on Camera 1"
    )
    times = await assistant(
        Interpretation(
            kind="question",
            question="times",
            order="lowest",
            event_type="Loitering",
        )
    ).handle(repo, "when is loitering shortest?")
    assert repo.highest is False
    assert times.items == ["Tuesdays 10:00–10:30: usually up to 40 s"]
    assert times.based_on == 6


class Rule:
    def __init__(self, number, description):
        self.override_id = UUID(int=number)
        self.description = description


@pytest.mark.anyio
async def test_u3_29_10_rules_are_removed_only_when_confirmed():
    repo = FakeRepo(rules=[Rule(1, "Don't flag Zone entry everywhere.")])
    result = await assistant(
        Interpretation(kind="remove", rule_source="ai")
    ).handle(repo, "remove the rules made with AI")

    assert result.kind == "proposal"
    assert result.sentences == [
        "Remove 1 rule made with AI?",
        "It stops applying to new events and stays in the history.",
    ]
    assert result.items == ["Don't flag Zone entry everywhere."]
    assert result.remove_ids == [UUID(int=1)]
    # Only rules made with AI, and only those wholly inside the scope.
    assert repo.rule_kinds == {"inside": True, "source": "ai"}

    none = await assistant(Interpretation(kind="remove")).handle(
        FakeRepo(), "remove my rules"
    )
    assert none.kind == "clarify"
    assert none.sentences == ["There are no such rules to remove."]


@pytest.mark.anyio
async def test_u3_29_10_a_removal_says_how_many_rules_are_left_out():
    repo = FakeRepo(
        rules=[Rule(n, f"Rule {n}.") for n in range(1, MAX_REMOVED + 11)]
    )
    result = await assistant(
        Interpretation(kind="remove", rule_source="ai")
    ).handle(repo, "remove the rules made with AI")

    assert result.sentences[0] == f"Remove {MAX_REMOVED} rules made with AI?"
    assert len(result.remove_ids) == MAX_REMOVED
    assert result.sentences[-1] == (
        "10 more rules are not included; confirm, then write it again"
        " to remove them."
    )

    one = FakeRepo(rules=[Rule(n, "") for n in range(1, MAX_REMOVED + 2)])
    result = await assistant(Interpretation(kind="remove")).handle(
        one, "remove my rules"
    )
    assert result.sentences[-1] == (
        "1 more rule is not included; confirm, then write it again"
        " to remove it."
    )


def test_an_unknown_choice_counts_as_not_given():
    reply = Interpretation(
        kind="question", question="Count", order="most", mode="FLAG"
    )
    assert (reply.question, reply.order, reply.mode) == ("", "", "flag")


def test_the_reply_format_stays_small_for_the_claude_api():
    """The Claude API compiles a grammar for the reply format and
    refuses one with too many nullable fields or enums."""
    schema = Interpretation.model_json_schema()
    nullable = [
        name
        for name, field in schema["properties"].items()
        if "anyOf" in field
    ]
    enums = [
        name for name, field in schema["properties"].items() if "enum" in field
    ]
    assert len(nullable) <= 2, nullable
    assert enums == ["kind"]
    assert len(schema["properties"]) <= 16
    # No optional fields: each one makes the grammar much larger.
    assert schema["required"] == list(schema["properties"])
    # Every question type is explained to the AI.
    for question in CHOICES["question"]:
        assert f'"{question}"' in INSTRUCTIONS
    # So is every severity of a Flag rule.
    for severity in CHOICES["severity"]:
        assert f'"{severity}"' in INSTRUCTIONS
