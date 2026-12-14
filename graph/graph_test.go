package graph

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, src := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStringRefsBecomeLazyDepsOfTheirLongestModulePrefix(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"settings/__init__.py":   "",
		"settings/base.py":       "EXT = ['rendering.template.i18n', 'api.example.com', 'rendering', 'six.moves.x']\n",
		"rendering/__init__.py":  "",
		"rendering/template.py":  "",
		"core/__init__.py":       "",
		"core/logic/__init__.py": "",
		"core/logic/account.py":  "",
		"testing/__init__.py":    "",
		"testing/patches.py":     "def start():\n    mock.patch('core.logic.account.run').start()\n",
		"api/__init__.py":        "",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}, StringRefDirs: []string{"settings"}})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]string{
		"settings/base.py":   {"rendering/template.py"},
		"testing/patches.py": {"core/logic/account.py"},
	} {
		f := res.Files[path]
		if len(f.Deps) != 0 || len(f.TypeDeps) != 0 {
			t.Errorf("%s: Deps=%v TypeDeps=%v, want none", path, f.Deps, f.TypeDeps)
		}
		if !reflect.DeepEqual(f.LazyDeps, want) {
			t.Errorf("%s: LazyDeps=%v, want %v", path, f.LazyDeps, want)
		}
		if len(f.ThirdParty) != 0 {
			t.Errorf("%s: ThirdParty=%v, want none", path, f.ThirdParty)
		}
	}
}

func TestStringRefsChainButDoNotFormBundles(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"a/__init__.py": "",
		"a/x.py":        "REF = 'a.y.thing'\n",
		"a/y.py":        "REF = 'a.x.thing'\nOTHER = 'a.z.thing'\n",
		"a/z.py":        "",
		"b/__init__.py": "",
		"b/w.py":        "REF = 'a.z.thing'\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}, StringRefDirs: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Bundles) != 0 {
		t.Errorf("Bundles = %+v, want none", res.Bundles)
	}
	if got := res.Files["a/x.py"].LazyDeps; !reflect.DeepEqual(got, []string{"a/y.py", "a/z.py"}) {
		t.Errorf("a/x.py LazyDeps = %v, want [a/y.py a/z.py]", got)
	}
	if got := res.Files["b/w.py"].LazyDeps; len(got) != 0 {
		t.Errorf("b/w.py LazyDeps = %v, want none: b is not a string-ref dir", got)
	}
}

func TestDataOfTheSamePackage(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"flags/BUILD.bazel":    "",
		"flags/__init__.py":    "",
		"flags/utils.py":       "import os\nP = os.path.join(os.path.dirname(__file__), 'control.json')\nQ = 'sub/rules.yaml'\nR = '../other/x.json'\nS = 'missing.json'\n",
		"flags/control.json":   "{}",
		"flags/sub/rules.yaml": "",
		"other/BUILD.bazel":    "",
		"other/x.json":         "{}",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	f := res.Files["flags/utils.py"]
	if !reflect.DeepEqual(f.Data, []string{"control.json", "sub/rules.yaml"}) {
		t.Errorf("Data = %v, want [control.json sub/rules.yaml]", f.Data)
	}
	if !reflect.DeepEqual(f.DataPackages, []string{"other"}) {
		t.Errorf("DataPackages = %v, want [other]", f.DataPackages)
	}
	if got := res.Exports["other"]; !reflect.DeepEqual(got, []string{"x.json"}) {
		t.Errorf("Exports[other] = %v, want [x.json]", got)
	}
}

func TestDataOfASubpackageIsExported(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"catalog/BUILD.bazel":            "",
		"catalog/__init__.py":            "",
		"catalog/consts.py":              "from os import path\nP = path.join(path.dirname(__file__), 'eval/data/products.txt')\n",
		"catalog/eval/BUILD.bazel":       "",
		"catalog/eval/data/products.txt": "",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	f := res.Files["catalog/consts.py"]
	if len(f.Data) != 0 || !reflect.DeepEqual(f.DataPackages, []string{"catalog/eval"}) {
		t.Errorf("Data = %v, DataPackages = %v, want none and [catalog/eval]", f.Data, f.DataPackages)
	}
	if got := res.Exports["catalog/eval"]; !reflect.DeepEqual(got, []string{"data/products.txt"}) {
		t.Errorf("Exports[catalog/eval] = %v, want [data/products.txt]", got)
	}
}

func TestRepoRootPathsAreData(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"libs/t/BUILD.bazel":          "",
		"libs/t/test_img.py":          "IMG = 'tests/img/a.jpg'\nHTML = 'libs/t/data/page.html'\nROUTE = 'api/v3/users.json'\nDIR = 'tests/img/sub.d'\n",
		"libs/t/data/page.html":       "",
		"tests/img/BUILD.bazel":       "",
		"tests/img/a.jpg":             "",
		"tests/img/sub.d/BUILD.bazel": "",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	f := res.Files["libs/t/test_img.py"]
	if !reflect.DeepEqual(f.Data, []string{"data/page.html"}) || !reflect.DeepEqual(f.DataPackages, []string{"tests/img"}) {
		t.Errorf("Data = %v, DataPackages = %v, want [data/page.html] and [tests/img]", f.Data, f.DataPackages)
	}
	if got := res.Exports["tests/img"]; !reflect.DeepEqual(got, []string{"a.jpg"}) {
		t.Errorf("Exports[tests/img] = %v, want [a.jpg]", got)
	}
}

func TestUnresolvedSettingsStringsAreKeptForThirdPartyLookup(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"settings/__init__.py": "",
		"settings/base.py":     "INSTALLED_APPS = ['django_extensions', 'os', 'settings.base']\n",
		"libs/x.py":            "Y = 'django_extensions'\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}, StringRefDirs: []string{"settings"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Files["settings/base.py"].StringModules; !reflect.DeepEqual(got, []string{"django_extensions"}) {
		t.Errorf("settings StringModules = %v, want [django_extensions]", got)
	}
	if got := res.Files["libs/x.py"].StringModules; len(got) != 0 {
		t.Errorf("libs StringModules = %v, want none", got)
	}
}

func TestDataInNewPythonPackageWithoutExistingBuildFile(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"BUILD.bazel":       "",
		"app/models.py":     "import os\nP = os.path.join(os.path.dirname(__file__), 'defaults.json')\n",
		"app/defaults.json": "{}",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	f := res.Files["app/models.py"]
	if !reflect.DeepEqual(f.Data, []string{"defaults.json"}) {
		t.Errorf("Data = %v, want [defaults.json]", f.Data)
	}
	if len(f.DataPackages) != 0 {
		t.Errorf("DataPackages = %v, want none", f.DataPackages)
	}
}

func TestBundleNameCollisionDisambiguatedDeterministically(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"a/__init__.py":   "",
		"a/b_c.py":        "def f():\n    import a.other1\n",
		"a/other1.py":     "import a.b_c\n",
		"a_b/__init__.py": "",
		"a_b/c.py":        "def g():\n    import a_b.other2\n",
		"a_b/other2.py":   "import a_b.c\n",
	})
	res1, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Bundles) != 2 {
		t.Fatalf("len(Bundles) = %d, want 2: %+v", len(res1.Bundles), res1.Bundles)
	}
	if res1.Bundles[0].Name == res1.Bundles[1].Name {
		t.Errorf("bundle names collided: %q", res1.Bundles[0].Name)
	}
	for _, b := range res1.Bundles {
		if !strings.HasPrefix(b.Name, "cycle_a_b_c_") {
			t.Errorf("bundle name %q does not have disambiguated prefix cycle_a_b_c_", b.Name)
		}
	}
	if !reflect.DeepEqual(res1.Bundles, res2.Bundles) {
		t.Errorf("non-deterministic bundles: %+v vs %+v", res1.Bundles, res2.Bundles)
	}
}

func TestDuplicateDataRefsAreDeduplicated(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"app/BUILD.bazel":   "",
		"app/models.py":     "import os\nA = os.path.join(os.path.dirname(__file__), 'defaults.json')\nB = './defaults.json'\nC = 'app/defaults.json'\n",
		"app/defaults.json": "{}",
	})
	res, err := Analyze(root, Config{Roots: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Files["app/models.py"].Data; !reflect.DeepEqual(got, []string{"defaults.json"}) {
		t.Errorf("Data = %v, want [defaults.json]", got)
	}
}

func TestAnalyzePropagatesReadError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read chmod 000 files")
	}
	root := t.TempDir()
	write(t, root, map[string]string{
		"app/unreadable.py": "import os\n",
	})
	target := filepath.Join(root, "app/unreadable.py")
	if err := os.Chmod(target, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o644) })
	if _, err := Analyze(root, Config{Roots: []string{"."}}); err == nil {
		t.Errorf("Analyze() error = nil, want read error")
	}
}

func TestImportsResolveAgainstTheLongestOwnRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc_a/api/__init__.py":                        "",
		"svc_a/api/models.py":                          "",
		"svc_b/api/__init__.py":                        "",
		"svc_b/api/models.py":                          "",
		"svc_b/api/views.py":                           "from api import models\n",
		"svc_b/api/migrations/__init__.py":             "",
		"svc_b/api/migrations/0001_initial.py":         "from ..models import Thing\n",
		"svc_b/api/management/__init__.py":             "",
		"svc_b/api/management/commands/__init__.py":    "",
		"svc_b/api/management/commands/send-report.py": "from ...models import Thing\n",
	})
	res, err := Analyze(root, Config{Roots: []string{".", "svc_a", "svc_b"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"svc_b/api/models.py"}
	for _, path := range []string{
		"svc_b/api/views.py",
		"svc_b/api/migrations/0001_initial.py",
		"svc_b/api/management/commands/send-report.py",
	} {
		if got := res.Files[path].Deps; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Deps = %v, want %v", path, got, want)
		}
	}
}

func TestNestedRootWinsOverItsParentRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"apps/backend/__init__.py":         "",
		"apps/backend/models.py":           "",
		"apps/billing/backend/__init__.py": "",
		"apps/billing/backend/models.py":   "",
		"apps/billing/backend/views.py":    "from backend import models\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"apps", "apps/billing"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"apps/backend/models.py"}
	if got := res.Files["apps/billing/backend/views.py"].Deps; !reflect.DeepEqual(got, want) {
		t.Errorf("apps/billing/backend/views.py: Deps = %v, want %v", got, want)
	}
}

func TestFileOutsideEveryRootStillResolvesAbsoluteImports(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc/lib/__init__.py": "",
		"svc/lib/util.py":     "",
		"tools/absolute.py":   "from lib import util\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"svc"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Files["tools/absolute.py"].Deps, []string{"svc/lib/util.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tools/absolute.py: Deps = %v, want %v", got, want)
	}
}

func TestRelativeImportsFromANonIdentifierDirectoryStayUnresolved(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc/lib/__init__.py":  "",
		"svc/lib/util.py":      "",
		"svc/api-v2/models.py": "",
		"svc/api-v2/views.py":  "from .models import Thing\nfrom lib import util\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"svc"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Files["svc/api-v2/views.py"].Deps, []string{"svc/lib/util.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc/api-v2/views.py: Deps = %v, want %v", got, want)
	}
}

func TestRelativeImportsStayInTheOwnRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc_a/api/__init__.py": "",
		"svc_a/api/helpers.py":  "",
		"svc_a/api/models.py":   "",
		"svc_b/api/__init__.py": "helpers = 1\n",
		"svc_b/api/peer.py":     "from . import helpers\n",
		"svc_b/api/views.py":    "from .models import Thing\n",
	})
	res, err := Analyze(root, Config{Roots: []string{".", "svc_a", "svc_b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Files["svc_b/api/peer.py"].Deps, []string{"svc_b/api/__init__.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc_b/api/peer.py: Deps = %v, want %v", got, want)
	}
	if got := res.Files["svc_b/api/views.py"].Deps; len(got) != 0 {
		t.Errorf("svc_b/api/views.py: Deps = %v, want none", got)
	}
}

func TestRelativeImportsDoNotClimbPastTheTopLevelPackage(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc/util.py":             "",
		"svc/main.py":             "from . import util\n",
		"svc/api/__init__.py":     "",
		"svc/api/views.py":        "from .. import util\n",
		"svc/api/0001_initial.py": "from ..util import thing\n",
		"svc/api/sub/__init__.py": "",
		"svc/api/sub/mod.py":      "from .. import views\n",
	})
	res, err := Analyze(root, Config{Roots: []string{"svc"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"svc/main.py", "svc/api/views.py", "svc/api/0001_initial.py"} {
		if got := res.Files[path].Deps; len(got) != 0 {
			t.Errorf("%s: Deps = %v, want none", path, got)
		}
	}
	if got, want := res.Files["svc/api/sub/mod.py"].Deps, []string{"svc/api/views.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc/api/sub/mod.py: Deps = %v, want %v", got, want)
	}
}

func TestPatchTargetsResolveAgainstTheOwnRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc_a/api/__init__.py": "",
		"svc_a/api/models.py":   "",
		"svc_b/api/__init__.py": "",
		"svc_b/api/models.py":   "",
		"svc_b/api/tests.py":    "def start():\n    mock.patch('api.models.run').start()\n",
	})
	res, err := Analyze(root, Config{Roots: []string{".", "svc_a", "svc_b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Files["svc_b/api/tests.py"].LazyDeps, []string{"svc_b/api/models.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc_b/api/tests.py: LazyDeps = %v, want %v", got, want)
	}
}

func TestAttributeOfTheOwnPackageInitWinsOverAnotherRootsModule(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"svc_a/api/__init__.py": "",
		"svc_a/api/foo.py":      "",
		"svc_b/api/__init__.py": "foo = 1\n",
		"svc_b/api/views.py":    "from api import foo\n",
	})
	res, err := Analyze(root, Config{Roots: []string{".", "svc_a", "svc_b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Files["svc_b/api/views.py"].Deps, []string{"svc_b/api/__init__.py"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc_b/api/views.py: Deps = %v, want %v", got, want)
	}
}
