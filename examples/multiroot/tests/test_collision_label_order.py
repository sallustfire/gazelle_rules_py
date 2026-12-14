"""Like test_collision_flip, but the repo-root module that imports util lives in //zz_late, whose label
sorts after //svc.

Bazel builds sys.path by walking deps in label order, so here svc comes before the repo root.
A module that resolves `import util` to the repo root's util.py must still get it.
"""

import app
import zz_late.mod


def test_root_module_keeps_root_util_whatever_the_label_order():
    assert zz_late.mod.WHICH == "root:util", zz_late.mod.WHICH
    assert app.WHICH == "root:util", app.WHICH
