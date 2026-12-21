"""Response-body checks shared by the raw HTTP QA probes and offline tests."""
import json


def _contains(actual, expected):
    if isinstance(expected, dict):
        return isinstance(actual, dict) and all(
            key in actual and _contains(actual[key], value)
            for key, value in expected.items()
        )
    return type(actual) is type(expected) and actual == expected


def body_matches(body, expected):
    if expected.startswith("json:"):
        try:
            return _contains(json.loads(body), json.loads(expected[5:]))
        except (TypeError, ValueError):
            return False
    return not expected or expected in body
