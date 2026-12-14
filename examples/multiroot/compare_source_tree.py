"""Runs each tests/test_*.py from the source tree, without Bazel and without pytest.

Each test gets the path Bazel gives the code under test: the rules_py_roots that contain it, in
the order rules_py_roots lists them. With --innermost-first, the same roots with the innermost
first instead, the order the PR's longest-root rule assumes. Usage, from this directory:
python3 compare_source_tree.py [--innermost-first]
"""

import os
import subprocess
import sys

ROOTS = {
    # test file: the containing roots of the module the test exercises, in rules_py_roots order.
    "test_sibling.py": [".", "svc_b"],
    "test_init_attr.py": [".", "svc_b"],
    "test_relative.py": [".", "svc_b"],
    "test_collision.py": [".", "svc"],
    "test_collision_flip.py": [".", "svc"],
    "test_collision_label_order.py": [".", "svc"],
    "test_nested.py": [".", "apps", "apps/billing"],
}

RUN = """
import runpy, sys
ns = runpy.run_path(sys.argv[1])
for name, fn in sorted(ns.items()):
    if name.startswith("test_"):
        fn()
"""

innermost_first = "--innermost-first" in sys.argv[1:]
here = os.path.dirname(os.path.abspath(__file__))
failed = 0
for test, roots in ROOTS.items():
    if innermost_first:
        roots = sorted(roots, key=lambda r: (r != ".", len(r)), reverse=True)
    env = dict(os.environ, PYTHONPATH=os.pathsep.join(os.path.join(here, r) for r in roots))
    proc = subprocess.run(
        [sys.executable, "-P", "-B", "-c", RUN, os.path.join("tests", test)],
        cwd=here, env=env, capture_output=True, text=True,
    )
    status = "PASS" if proc.returncode == 0 else "FAIL"
    failed += proc.returncode != 0
    detail = "" if proc.returncode == 0 else " " + proc.stderr.strip().splitlines()[-1]
    print(f"{status} {test} (PYTHONPATH={':'.join(roots)}){detail}")
sys.exit(1 if failed else 0)
