"""`from api import foo` in svc_b, where svc_b/api/__init__.py defines foo and svc_a has api/foo.py.

Python finds package `api` first, then reads `foo` from it. Path for svc_b code: . svc_b
"""

import api.consumer


def test_attribute_of_own_package_init():
    assert api.consumer.WHICH == "svc_b/api:__init__", api.consumer.WHICH
