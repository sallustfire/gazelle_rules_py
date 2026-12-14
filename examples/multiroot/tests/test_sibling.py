"""Sibling services both define `api`; svc_b's views must get svc_b's models.

Path for svc_b code (containing roots in rules_py_roots order): . svc_b
"""

import api.views


def test_sibling_service_package():
    assert api.views.WHICH == "svc_b/api:models", api.views.WHICH
