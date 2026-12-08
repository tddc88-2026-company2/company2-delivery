"""Answers to questions about baselines, written by Part 3 (T3-29).

The AI only works out what a question asks about (services/
baseline_assistant.py). The answer is written here from the stored
baselines and rules, with fixed patterns chosen for the situation, so
every number and name in it is right and nothing but the user's text
and names is sent to the AI (U3-29-05, U3-29-08).

The patterns answer the question first, then give the usual case and
the exceptions, in the user's own names and plain times. The rules
themselves are listed under the answer, one per line, by the caller.
"""

from typing import List, Optional

from datetime import datetime, timedelta
from typing import Tuple

from domain.rule_text import measure_text, slot_time

# What a question can ask about.
QUESTIONS = ("threshold", "flagged", "usual", "changes", "learned", "times")

WEEKDAYS = (
    "Monday",
    "Tuesday",
    "Wednesday",
    "Thursday",
    "Friday",
    "Saturday",
    "Sunday",
)

# Part 2 recalculates the baselines this often.
RECALCULATION_DAYS = 14

# Examples of what can be written, for a text the AI did not understand.
# The Baselines view shows the same kinds as clickable examples.
EXAMPLES = (
    "Flag loitering above 3 minutes for people on weekdays 10–13",
    "Don't flag zone entries on weekends",
    "Which threshold applies to fast movement on Thursdays?",
    "How long do people usually stay on Monday mornings?",
    "Has Camera 1 been learned yet?",
    "When are bags picked up most often?",
    "Remove the rules made with AI",
)


def _percentile(facts: dict) -> Optional[str]:
    """ "P95" or "P99" when most baselines use it as their default."""
    p95, p99 = facts.get("default_p95") or 0, facts.get("default_p99") or 0
    if not p95 and not p99:
        return None
    return "P99" if p99 >= p95 else "P95"


def _where(scope: str) -> str:
    return f" {scope}" if scope else ""


def _plural(count: int, word: str) -> str:
    return f"{count} {word}" + ("" if count == 1 else "s")


def _rules_lead(rules: int, text: str) -> List[str]:
    return [text] if rules else []


def nothing_learned(
    event_type: str, scope: str, is_boolean: bool, rules: int
) -> List[str]:
    """For a context without baselines."""
    first = f"Nothing has been learned for {event_type}{_where(scope)} yet"
    if is_boolean:
        first += ", but every event is flagged unless a rule says otherwise."
    elif rules:
        first += ", so only your own limit can flag anything there."
    else:
        first += ", so nothing is flagged there unless you set your own limit."
    return [first] + _rules_lead(rules, "These rules apply there:")


def threshold_answer(
    event_type: str,
    scope: str,
    is_boolean: bool,
    facts: dict,
    rules: int,
) -> List[str]:
    """Which threshold applies: the usual case first, then the rules."""
    total = facts.get("total") or 0
    if not total:
        return nothing_learned(event_type, scope, is_boolean, rules)
    if is_boolean:
        return flagged_answer(event_type, scope, True, facts, rules)
    where = _where(scope)
    unit = (facts.get("units") or [None])[0]
    percentile = _percentile(facts)
    typical = measure_text(facts.get("default_threshold"), unit)
    defaults = facts.get("defaults") or 0
    if defaults == total:
        return [
            f"The default applies to {event_type}{where}: it is flagged "
            + (f"above each baseline's {percentile}, " if percentile else "")
            + f"usually around {typical}."
        ]
    if not defaults:
        return [
            f"Your own rules decide it for {event_type}{where}, on all "
            f"{_plural(total, 'baseline')}:"
        ]
    return [
        f"Mostly the default for {event_type}{where}: on {defaults} of "
        f"{total} baselines it is flagged "
        + (f"above their {percentile}, " if percentile else "")
        + f"usually around {typical}."
    ] + _rules_lead(rules, "The rest follow your rules:")


def flagged_answer(
    event_type: str,
    scope: str,
    is_boolean: bool,
    facts: dict,
    rules: int,
) -> List[str]:
    """Whether events are flagged: yes, no or partly, and why."""
    total = facts.get("total") or 0
    if not total:
        return nothing_learned(event_type, scope, is_boolean, rules)
    where = _where(scope)
    ignored = facts.get("ignored") or 0
    if not is_boolean:
        if ignored == total:
            return [f"No, {event_type} is not flagged{where}."]
        return [
            f"Yes, {event_type} is flagged{where} when it is unusual."
        ] + threshold_answer(event_type, scope, False, facts, rules)
    if not ignored:
        return [f"Yes, {event_type} is flagged{where}: every event counts."]
    if ignored == total:
        return [
            f"No, {event_type} is not flagged{where}; it is turned off."
        ] + _rules_lead(rules, "By:")
    return [
        f"Partly: {event_type} is flagged{where} on {total - ignored} of "
        f"{total} baselines, and turned off on the rest."
    ] + _rules_lead(rules, "Turned off by:")


def usual_answer(
    event_type: str, scope: str, is_boolean: bool, facts: dict
) -> List[str]:
    """What is usual: the typical P95 and P99, or the usual rate."""
    total = facts.get("total") or 0
    where = _where(scope)
    if not total:
        return [
            f"Nothing has been learned for {event_type}{where} yet, so "
            "there is no usual value to compare with."
        ]
    if is_boolean:
        rate = facts.get("rate")
        if rate is None:
            return [f"There is no usual rate for {event_type}{where} yet."]
        if rate < 0.05:
            return [
                f"{event_type}{where} is rare: in most half hours it does "
                "not happen at all."
            ]
        return [
            f"{event_type}{where} usually happens about "
            f"{measure_text(rate, 'events_per_30min')}."
        ]
    unit = (facts.get("units") or [None])[0]
    p95, p99 = facts.get("p95"), facts.get("p99")
    if p95 is None:
        return [f"There is no usual value for {event_type}{where} yet."]
    sentences = [
        f"For {event_type}{where}, values are usually under "
        f"{measure_text(p95, unit)}."
    ]
    if p99 is not None:
        sentences.append(
            f"Only about 1 in 100 goes past {measure_text(p99, unit)}."
        )
    return sentences


# How "changes" says which rules it lists, by rule_source.
MADE_BY = {"ai": "made with AI", "user": "made by hand"}


def changes_answer(scope: str, rules: int, source: str = "") -> List[str]:
    """Which rules the user has set here; source "ai" or "user" for
    only those made with AI or by hand."""
    where = _where(scope)
    made = MADE_BY.get(source)
    if made:
        if not rules:
            return [f"No rules{where} were {made}."]
        if rules == 1:
            return [f"One rule{where} was {made}:"]
        return [f"{rules} rules{where} were {made}:"]
    if not rules:
        return [f"No rules{where}: everything uses the default."]
    if rules == 1:
        return [f"One rule applies{where}:"]
    return [f"{rules} rules apply{where}:"]


def _ago(moment: Optional[datetime], now: datetime) -> str:
    if moment is None:
        return "an unknown time ago"
    days = (now - moment).days
    if days <= 0:
        return "today"
    return "yesterday" if days == 1 else f"{days} days ago"


def learned_answer(
    subject: str, scope: str, history: dict, now: datetime
) -> List[str]:
    """Whether baselines exist, when they were last calculated, from
    how much data, and when the next calculation is due."""
    total = history.get("total") or 0
    where = _where(scope)
    about = f" for {subject}" if subject else ""
    if not total:
        return [
            f"No, nothing has been learned{about}{where} yet. "
            f"Baselines are calculated every {RECALCULATION_DAYS} days "
            "from the history the system has."
        ]
    computed = history.get("computed_at")
    sentences = [
        f"Yes, there {'is' if total == 1 else 'are'} "
        f"{_plural(total, 'baseline')}{about}{where}, last calculated "
        f"{_ago(computed, now)}."
    ]
    start, end = history.get("training_start"), history.get("training_end")
    if start and end:
        weeks = max(1, round((end - start).days / 7))
        samples = round(history.get("samples") or 0)
        sentences.append(
            f"They are learned from about {_plural(weeks, 'week')} of history"
            + (f", typically {samples} observations each." if samples else ".")
        )
    demo = history.get("demo") or 0
    if demo:
        sentences.append(
            f"{demo} of them are demo baselines, made because there was "
            "too little history."
        )
    if computed is not None:
        due = computed + timedelta(days=RECALCULATION_DAYS)
        sentences.append(
            "The next calculation is due "
            + ("now." if due <= now else f"in {(due - now).days + 1} days.")
        )
    return sentences


def _slot_text(row: dict) -> str:
    slot = row["time_slot"]
    return (
        f"{WEEKDAYS[row['weekday'] - 1]}s "
        f"{slot_time(slot)}–{slot_time(slot + 1)}"
    )


def times_answer(
    event_type: str,
    scope: str,
    rows: List[dict],
    highest: bool,
    is_boolean: bool,
) -> Tuple[List[str], List[str]]:
    """When values are usually highest or lowest."""
    where = _where(scope)
    if not rows:
        return [f"Nothing has been learned for {event_type}{where} yet."], []
    if is_boolean:
        lead = (
            f"{event_type}{where} usually happens most on:"
            if highest
            else f"{event_type}{where} usually happens least on:"
        )
    else:
        lead = (
            f"{event_type}{where} usually reaches its highest values on:"
            if highest
            else f"{event_type}{where} usually has its lowest values on:"
        )
    items = [
        f"{_slot_text(row)}: usually up to "
        f"{measure_text(row['value'], row['unit'])}"
        for row in rows
    ]
    return [lead], items
