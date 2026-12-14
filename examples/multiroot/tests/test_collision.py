"""svc/app.py does `import util`; both util.py (repo root) and svc/util.py exist.

Path for svc code (containing roots in rules_py_roots order): . svc, so the repo root's util wins.
"""

import app


def test_parent_root_wins_collision():
    assert app.WHICH == "root:util", app.WHICH
