"""apps/billing/backend/views.py does `from backend import models`; roots apps and apps/billing both
define a top-level `backend`.

Path for apps/billing code (containing roots in rules_py_roots order): . apps apps/billing, so
apps/backend wins.
"""

from billing.backend import views


def test_parent_root_wins_nested_roots():
    assert views.WHICH == "apps/backend:models", views.WHICH
