import io
import json
import runpy
import unittest
from pathlib import Path
from unittest.mock import patch

CHECK = runpy.run_path(str(Path(__file__).with_name("check-release-channels.py")))[
    "check"
]
BASE = "0.0.0-unstable.20261123.1b818be"
NEXT = "0.0.0-unstable.202612011200.123.1"


class ChannelTest(unittest.TestCase):
    def test_cutover_requires_all_nine_confirmed_pointers(self):
        for last in (BASE, None, "0.0.0-unstable.20261122.aaaaaaa"):
            with self.subTest(last=last):
                urls = []

                def fetch(url, timeout, urls=urls, last=last):
                    urls.append(url)
                    value = last if len(urls) == 9 else BASE
                    return io.BytesIO(
                        json.dumps({"unstable": value} if value else {}).encode()
                    )

                if last == BASE:
                    CHECK("unstable", NEXT, fetch)
                else:
                    with self.assertRaisesRegex(ValueError, "nine unstable tags"):
                        CHECK("unstable", NEXT, fetch)
                self.assertEqual(len(set(urls)), 9)

    def test_stable_does_not_require_next(self):
        CHECK("stable", "2.0.0", lambda *a, **k: io.BytesIO(b'{"latest":"1.0.0"}'))

    def test_preview_retains_only_a_coherent_rc(self):
        preview = "0.0.0-preview.202612011200.123.1"

        def fetch(url, timeout):
            target = preview if "win32" in url else "1.0.0-rc.3"
            return io.BytesIO(json.dumps({"next": target}).encode())

        with self.assertRaisesRegex(ValueError, "split next"):
            CHECK("prerelease", preview, fetch)
        CHECK(
            "prerelease", preview, lambda *a, **k: io.BytesIO(b'{"next":"1.0.0-rc.3"}')
        )

    def test_newer_stable_stops_admission(self):
        with self.assertRaisesRegex(ValueError, "newer latest"):
            CHECK("stable", "1.9.9", lambda *a, **k: io.BytesIO(b'{"latest":"2.0.0"}'))

    def test_unrecognized_pointer_does_not_authorize_publication(self):
        with (
            patch.dict(
                "os.environ",
                {
                    "PREPARATION_WORKFLOW_ID": "42",
                    "PREPARATION_RUN_NUMBER": "8",
                    "PREPARATION_ATTEMPT": "1",
                },
            ),
            self.assertRaisesRegex(ValueError, "unknown unstable"),
        ):
            CHECK(
                "unstable",
                NEXT,
                lambda *a, **k: io.BytesIO(b'{"unstable":"unexpected"}'),
            )


if __name__ == "__main__":
    unittest.main()
