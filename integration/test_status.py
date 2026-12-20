"""Check that absent, malformed or stale observations cannot look healthy."""

from datetime import datetime, timedelta, timezone
import json
import unittest

from status import UNAVAILABLE, render


class StatusRenderingTest(unittest.TestCase):
    def test_valid_empty_and_nonzero_observations(self):
        for count in (0, 3):
            data = dict(workers_available=count, jobs_active=count, tiles_queued=count,
                        tiles_running=count, observed_at=datetime.now(timezone.utc).isoformat())
            self.assertIn(f"{count} available workers", render(json.dumps(data)))

    def test_invalid_observation_is_unavailable(self):
        valid = dict(workers_available=0, jobs_active=0, tiles_queued=0,
                     tiles_running=0, observed_at=datetime.now(timezone.utc).isoformat())
        missing = valid.copy()
        del missing["observed_at"]
        for raw in (
            "not JSON", "null", "[]", "{}", json.dumps(missing),
            json.dumps(valid | {"workers_available": -1}),
            json.dumps(valid | {"workers_available": True}),
            json.dumps(valid | {"observed_at": None}),
            json.dumps(valid | {"observed_at": "not a timestamp"}),
            json.dumps(valid | {"observed_at": datetime.now().isoformat()}),
            json.dumps(valid | {"observed_at": (datetime.now(timezone.utc)-timedelta(minutes=1)).isoformat()}),
            json.dumps(valid | {"observed_at": (datetime.now(timezone.utc)+timedelta(minutes=1)).isoformat()}),
            json.dumps(valid | {"nodes": ["private-fixture"]}),
        ):
            with self.subTest(raw=raw):
                self.assertEqual(UNAVAILABLE, render(raw))


if __name__ == "__main__":
    unittest.main()
