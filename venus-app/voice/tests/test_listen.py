import pytest

from benchmark.listen import QUESTIONS, STEPS, report, same


@pytest.mark.parametrize("heard, said, right", [
    ("What is 15% of $80?", "What is fifteen percent of eighty dollars?", True),
    ("Set a timer for 10 minutes.", "Set a timer for ten minutes.", True),
    ("Set a timer for 2 minutes.", "Set a timer for ten minutes.", False),
])
def test_numbers_match_however_they_are_written(heard, said, right):
    assert same(heard, said) is right


def test_report_counts_fallbacks_and_cut_offs():
    asked = {"question": QUESTIONS[0], "ears": "google", "by": "Whisper", "right": True, "early": False, "gap": 0}
    asked |= {name: .5 for name, _ in STEPS} | {"total": 2.5}
    pause = {"pause": "a | b", "ears": "google", "by": "Google", "cut_short": True, "heard": ["a", "a b"]}
    out = report([asked, pause])
    assert "Fell back to Whisper 1 times" in out
    assert "1 of 1. The rest still arrived in 1" in out
    assert "| 2.50 | 2.50 |" in out
