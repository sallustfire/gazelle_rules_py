# Multiple import roots

This module pins how `gazelle_rules_py` resolves imports when `rules_py_roots` lists several roots
whose packages collide. Each case under `tests/` asserts which file Python actually loaded, and runs
two ways:

- **Bazel:** `bazel run //:gazelle`, then `bazel test //tests:all`. Bazel only puts the files
  Gazelle declared into the runfiles, so the test sees Gazelle's choice, and never the conflicting
  file a source-tree run would find.
- **Source tree:** `python3 compare_source_tree.py`. This runs each test with plain Python. The
  path is the roots that contain the code under test, in `rules_py_roots` order.

The tests assert the source-tree answer. A case that passes from the source tree and fails under
Bazel is a split brain: the build graph and a plain Python run disagree about which code runs.

## Roots

```
# gazelle:rules_py_roots .,svc_a,svc_b,svc,apps,apps/billing
```

| Case | Layout | Code under test |
| --- | --- | --- |
| `test_sibling` | `svc_a/api` and `svc_b/api` both exist | `svc_b/api/views.py`: `from api import models` |
| `test_relative` | `svc_b/api/__init__.py` defines `helpers`; `svc_a/api/helpers.py` exists | `svc_b/api/peer.py`: `from . import helpers` |
| `test_init_attr` | `svc_b/api/__init__.py` defines `foo`; `svc_a/api/foo.py` exists | `svc_b/api/consumer.py`: `from api import foo` |
| `test_collision` | `util.py` and `svc/util.py` | `svc/app.py`: `import util` |
| `test_collision_flip` | as above, plus `rootmod.py` (`import util`) in the same test | `svc/app.py` and `rootmod.py` |
| `test_collision_label_order` | as above, but the repo-root importer is `zz_late/mod.py`, whose label sorts after `//svc` | `svc/app.py` and `zz_late/mod.py` |
| `test_nested` | `apps/backend` and `apps/billing/backend` | `apps/billing/backend/views.py`: `from backend import models` |
| (BUILD only) | `svc_b/api/migrations/0001_initial.py`: `from ..models import WHO` | its `deps` in `svc_b/api/migrations/BUILD.bazel` |

## Results

P is pass, F is fail, with the file Python loaded instead. Recorded 2026-12-14 with rules_py
`fa9c176` and Python 3.11.

| Case | Source tree, configured order | Source tree, innermost first | Bazel, `8541f00` (before PR #1) | Bazel, PR #1 | Bazel, PR #1 + review fixes | Bazel, configured-order prototype | Bazel, prototype + root-first lookup |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `test_sibling` | P | P | F `svc_a/api/models` | P | P | P | P |
| `test_relative` | P | P | P | F `svc_a/api/helpers` | P | P | P |
| `test_init_attr` | P | P | F `svc_a/api/foo` | F `svc_a/api/foo` | F `svc_a/api/foo` | F `svc_a/api/foo` | P |
| `test_collision` | P | F `svc/util` | P | F `svc/util` | F `svc/util` | P | P |
| `test_collision_flip` | P | F `svc/util` | P | P | P | P | P |
| `test_collision_label_order` | P | F `svc/util` | P | F `svc/util` | F `svc/util` | P | P |
| `test_nested` | P | F `apps/billing/backend` | P | F `apps/billing/backend` | F `apps/billing/backend` | P | P |
| migration deps | | | none | `//svc_b/api:models` | `//svc_b/api:models` | `//svc_b/api:models` | `//svc_b/api:models` |

The checked-in BUILD files are what PR #1's Gazelle generates, so `bazel test //tests:all` here
shows the PR #1 column. To get another column, point the module at another checkout:
`--override_module=gazelle_rules_py=<path>` on both `bazel run //:gazelle` and `bazel test`.

## What the results show

**How Bazel builds `sys.path`.** rules_py adds each target's `imports` while it walks the deps in
label order, and keeps the first occurrence of each. Gazelle's formatter sorts `imports`, so within
one target the innermost root comes first (`.` before `..`). Neither ordering is the
`rules_py_roots` order. When two candidates for a name are both in the runfiles, which one wins
depends on how the deps' labels happen to sort.

**`test_collision_flip` and `test_collision_label_order` differ only in a label.** In the first,
`//:rootmod` sorts before `//svc:app`, so the repo root is on the path first and both modules get
`util.py`. In the second, `//zz_late:mod` sorts after `//svc:app`. `zz_late/mod.py` declares
`//:util`, but loads `svc/util.py`. Under the longest-root rule, Gazelle declares `svc/util.py` for
`svc/app.py` and `util.py` for `zz_late/mod.py`. Python has one `util` per process, so no single
path order can satisfy both.

**The configured-order rule describes one path.** It tries the containing roots in
`rules_py_roots` order, then the rest. For roots that contain one another, every file resolves the
way a single `PYTHONPATH` in that order would, so Bazel and the source tree agree. Sibling roots
(`svc_a`, `svc_b`) never contain the same file, so both rules agree there.

**Libraries don't depend on their package's `__init__.py`.** `svc_b/api/consumer.py` gets no dep on
`//svc_b/api:__init__`. Under Bazel, `api` then becomes a namespace package spanning `svc_a/api` and
`svc_b/api`. That is why `test_init_attr` loads svc_a's `foo` until Gazelle declares the
`__init__.py` itself. The root-first lookup makes it do so.

**No single path order matches PR #1 in every case.** A source-tree run in configured order
disagrees with it on `test_collision`, `test_collision_label_order` and `test_nested`. A run with
the innermost root first agrees on those, but disagrees on `test_collision_flip`, where the PR's
Bazel run loads `util.py` and the innermost-first run loads `svc/util.py`. Which order a repo's
own tooling uses (pytest `pythonpath`, an IDE) decides which answers are right, so the
`rules_py_roots` docs should say which order is meant.
