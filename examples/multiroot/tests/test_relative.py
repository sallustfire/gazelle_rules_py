"""`from . import helpers` in svc_b/api, where svc_b/api/__init__.py defines helpers and svc_a has api/helpers.py.

A relative import only ever looks inside its own package. Path for svc_b code: . svc_b
"""

import api.peer


def test_relative_import_stays_in_own_package():
    assert api.peer.WHICH == "svc_b/api:__init__", api.peer.WHICH
