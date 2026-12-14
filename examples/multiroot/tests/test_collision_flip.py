"""Same as test_collision, but this test also depends on rootmod.py, which imports the repo root's util.

That puts util.py into the runfiles as well, so Bazel's answer for app.WHICH can change with
what else is in the test.
"""

import app
import rootmod


def test_parent_root_wins_collision_with_root_util_present():
    assert rootmod.WHICH == "root:util", rootmod.WHICH
    assert app.WHICH == "root:util", app.WHICH
