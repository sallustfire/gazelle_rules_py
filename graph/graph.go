// Package graph builds the import graph of every Python file in a repository and turns it into
// the deps, lazy_deps and type_deps of one py_library per file.
//
// Top-level imports become deps. The few top-level imports that close an import-time cycle are
// demoted to lazy_deps, so deps stay acyclic without merging files into one target. Because a
// materializer runs only one hop, lazy_deps must cover everything a file reaches through lazy
// edges; listing that closure file by file would take thousands of labels per library, so every
// cycle of the full graph becomes one bundle target and lazy_deps name bundles instead.
package graph

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/rules-py/gazelle_rules_py/pyscan"
)

//go:embed stdlib.txt
var stdlibList string

// Config selects the files to analyze and how their modules are named.
type Config struct {
	// Roots are the directories on sys.path for first-party code, relative to the repository
	// root ("." for the root itself), in the order Python searches them.
	Roots []string
	// Skip lists directories, relative to the repository root, whose files are not analyzed.
	Skip []string
	// StringRefDirs lists directories, relative to the repository root, whose dotted strings
	// name modules, as in settings packages. `patch(...)` targets count anywhere.
	StringRefDirs []string
}

// File is the analysis of one Python file.
type File struct {
	Path string
	// Deps, LazyDeps and TypeDeps are the first-party files (repository-relative paths) or
	// bundles (Bundle.Name) the file depends on, sorted.
	Deps, LazyDeps, TypeDeps []string
	// ThirdParty maps each imported module that is neither first-party nor in the standard
	// library to the strongest kind it is imported with.
	ThirdParty map[string]pyscan.Kind
	// StringModules are the names in strings of a string-ref directory that are neither
	// first-party nor standard library; resolvers keep the ones that name a third-party module.
	StringModules []string
	// Data are the files of the same package that the file opens through `__file__`, relative to
	// the package, and the packages whose DataGroup holds the ones of other packages, sorted.
	Data, DataPackages []string
}

// Bundle is one cycle of the graph that lazy_deps point at as a whole.
type Bundle struct {
	Name    string
	Members []string
}

// Result is the analysis of a repository.
type Result struct {
	Files   map[string]*File
	Bundles []Bundle
	// Exports maps a package to the files of it, relative to it, that Python files of other
	// packages open through `__file__`, sorted. The package exports them as DataGroup.
	Exports map[string][]string
}

// DataGroup is the name of the filegroup through which a package exports the data files that
// Python files of other packages open.
const DataGroup = "py_data"

// Analyze scans every Python file under root and computes its dependencies.
func Analyze(root string, cfg Config) (*Result, error) {
	paths, err := pythonFiles(root, cfg.Skip)
	if err != nil {
		return nil, err
	}
	scans, dataRefs, err := scanAll(root, paths)
	if err != nil {
		return nil, err
	}
	index := moduleIndex(paths, cfg.Roots)
	stdlib := map[string]bool{}
	for _, name := range strings.Fields(stdlibList) {
		stdlib[name] = true
	}

	pyDirs := map[string]bool{}
	for _, p := range paths {
		pyDirs[Dir(p)] = true
	}
	pkgCache := map[string]string{}

	g := newGraph()
	files := map[string]*File{}
	exports := map[string]map[string]bool{}
	for i, p := range paths {
		f := &File{Path: p, ThirdParty: map[string]pyscan.Kind{}}
		f.Data, f.DataPackages = packageData(root, p, dataRefs[i], pyDirs, pkgCache, exports)
		files[p] = f
		g.add(p)
		own := ownPackage(p, cfg.Roots)
		for _, imp := range scans[i] {
			if imp.Kind == pyscan.StringRef {
				if !imp.Patched && !underAny(p, cfg.StringRefDirs) {
					continue
				}
				if target, ok := resolveString(imp.Module, own, index, cfg.Roots); ok {
					if target != p {
						g.edge(p, target, pyscan.StringRef)
					}
				} else if !imp.Patched && !stdlib[strings.SplitN(imp.Module, ".", 2)[0]] {
					f.StringModules = append(f.StringModules, imp.Module)
				}
				continue
			}
			target, ok := resolve(imp, own, index, cfg.Roots)
			if ok {
				if target != p {
					g.edge(p, target, imp.Kind)
				}
				continue
			}
			top := strings.SplitN(imp.Module, ".", 2)[0]
			if imp.Level > 0 || top == "" || stdlib[top] {
				continue
			}
			module := imp.Module
			if imp.Name != "" && imp.Name != "*" {
				module += "." + imp.Name
			}
			if k, seen := f.ThirdParty[module]; !seen || strongerThan(imp.Kind, k) {
				f.ThirdParty[module] = imp.Kind
			}
		}
	}

	g.demoteCycleClosingEdges()
	bundleOf, bundles := g.bundles()
	for p, f := range files {
		f.Deps = sortedKeys(g.eager[p])
		f.LazyDeps = g.lazyEntries(p, bundleOf, bundles)
		types := map[string]bool{}
		for t := range g.typing[p] {
			if _, eager := g.eager[p][t]; !eager {
				types[t] = true
			}
		}
		f.TypeDeps = sortedKeys(types)
	}
	exported := map[string][]string{}
	for pkg, set := range exports {
		exported[pkg] = sortedKeys(set)
	}
	return &Result{Files: files, Bundles: bundles, Exports: exported}, nil
}

func kindRank(k pyscan.Kind) int {
	switch k {
	case pyscan.TopLevel:
		return 3
	case pyscan.Deferred:
		return 2
	case pyscan.TypeOnly:
		return 1
	default:
		return 0
	}
}

func strongerThan(a, b pyscan.Kind) bool {
	return kindRank(a) > kindRank(b)
}

func pythonFiles(root string, skip []string) ([]string, error) {
	skipped := map[string]bool{".git": true, "node_modules": true}
	for _, s := range skip {
		skipped[filepath.Clean(s)] = true
	}
	var paths []string
	err := filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, full)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (skipped[rel] || skipped[d.Name()] || strings.HasPrefix(d.Name(), "bazel-")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".py") && d.Type().IsRegular() {
			paths = append(paths, rel)
		}
		return nil
	})
	sort.Strings(paths)
	return paths, err
}

func scanAll(root string, paths []string) ([][]pyscan.Import, [][]string, error) {
	out := make([][]pyscan.Import, len(paths))
	data := make([][]string, len(paths))
	errs := make([]error, len(paths))
	var wg sync.WaitGroup
	work := make(chan int)
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				src, err := os.ReadFile(filepath.Join(root, paths[i]))
				if err != nil {
					errs[i] = err
					continue
				}
				out[i] = pyscan.Scan(src)
				data[i] = pyscan.DataRefs(src)
			}
		}()
	}
	for i := range paths {
		work <- i
	}
	close(work)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, nil, err
		}
	}
	return out, data, nil
}

type rootedName struct{ root, name string }

func moduleNames(p string, roots []string) []rootedName {
	var names []rootedName
	for _, root := range roots {
		rel := p
		if root != "." {
			if !strings.HasPrefix(p, root+"/") {
				continue
			}
			rel = strings.TrimPrefix(p, root+"/")
		}
		parts := strings.Split(strings.TrimSuffix(rel, ".py"), "/")
		if parts[len(parts)-1] == "__init__" {
			parts = parts[:len(parts)-1]
		}
		if len(parts) > 0 && allIdentifiers(parts) {
			names = append(names, rootedName{root, strings.Join(parts, ".")})
		}
	}
	return names
}

func allIdentifiers(parts []string) bool {
	for _, p := range parts {
		if p == "" || strings.ContainsAny(p, "-. ") || (p[0] >= '0' && p[0] <= '9') {
			return false
		}
	}
	return true
}

func moduleIndex(paths, roots []string) map[string]map[string]string {
	index := map[string]map[string]string{}
	for _, p := range paths {
		for _, n := range moduleNames(p, roots) {
			if index[n.name] == nil {
				index[n.name] = map[string]string{}
			}
			if _, taken := index[n.name][n.root]; !taken {
				index[n.name][n.root] = p
			}
		}
	}
	return index
}

// ownedPackage is where a file sits among the import roots: root is the root its absolute
// imports try first ("." when no root contains it), and pkg is its directory below that root,
// the package its relative imports climb from. pkgKnown is false when no root contains the
// file or a directory of pkg is not an identifier; relative imports then stay unresolved.
type ownedPackage struct {
	root     string
	pkg      []string
	pkgKnown bool
	// containing lists the roots that contain the file, in rules_py_roots order.
	containing []string
}

// ownPackage places p under the longest root that contains it.
func ownPackage(p string, roots []string) ownedPackage {
	own := ownedPackage{root: "."}
	found := false
	for _, root := range roots {
		if root == "." {
			found = true
			own.containing = append(own.containing, root)
			continue
		}
		if strings.HasPrefix(p, root+"/") {
			own.containing = append(own.containing, root)
		}
		if strings.HasPrefix(p, root+"/") && (own.root == "." || len(root) > len(own.root)) {
			own.root = root
			found = true
		}
	}
	if !found {
		return own
	}
	dir := Dir(p)
	if own.root != "." {
		dir = strings.TrimPrefix(strings.TrimPrefix(dir, own.root), "/")
	}
	if dir == "" || dir == "." {
		own.pkgKnown = true
		return own
	}
	parts := strings.Split(dir, "/")
	if allIdentifiers(parts) {
		own.pkg = parts
		own.pkgKnown = true
	}
	return own
}

func resolve(imp pyscan.Import, own ownedPackage, index map[string]map[string]string, roots []string) (string, bool) {
	module := imp.Module
	search := append(append([]string{}, own.containing...), roots...)
	if imp.Level > 0 {
		if !own.pkgKnown || imp.Level > len(own.pkg) {
			return "", false
		}
		base := append([]string{}, own.pkg[:len(own.pkg)-(imp.Level-1)]...)
		if module != "" {
			base = append(base, module)
		}
		module = strings.Join(base, ".")
		// A relative import names a module of the importer's own package, never one that
		// another root happens to define under the same name.
		search = []string{own.root}
	}
	qualified := ""
	if imp.Name != "" && imp.Name != "*" {
		qualified = imp.Name
		if module != "" {
			qualified = module + "." + imp.Name
		}
	}
	// Python settles the root first, where it finds the package, then reads the name from it, so
	// a submodule of another root never wins over an attribute of the package's __init__.py.
	for _, r := range search {
		if qualified != "" {
			if f, ok := index[qualified][r]; ok {
				return f, true
			}
		}
		if f, ok := index[module][r]; ok {
			return f, true
		}
	}
	return "", false
}

func resolveString(name string, own ownedPackage, index map[string]map[string]string, roots []string) (string, bool) {
	parts := strings.Split(name, ".")
	for n := len(parts); n >= 2; n-- {
		if target, ok := resolve(pyscan.Import{Module: strings.Join(parts[:n], ".")}, own, index, roots); ok {
			return target, true
		}
	}
	return "", false
}

type set map[string]struct{}

type graph struct {
	nodes                        []string
	eager, lazy, typing, strings map[string]set
}

func newGraph() *graph {
	return &graph{eager: map[string]set{}, lazy: map[string]set{}, typing: map[string]set{}, strings: map[string]set{}}
}

func (g *graph) add(n string) { g.nodes = append(g.nodes, n) }

func (g *graph) edge(from, to string, kind pyscan.Kind) {
	var m map[string]set
	switch kind {
	case pyscan.TopLevel:
		m = g.eager
	case pyscan.Deferred:
		m = g.lazy
	case pyscan.TypeOnly:
		m = g.typing
	case pyscan.StringRef:
		m = g.strings
	default:
		return
	}
	if m[from] == nil {
		m[from] = set{}
	}
	m[from][to] = struct{}{}
}

func (g *graph) demoteCycleClosingEdges() {
	const (
		unseen = iota
		open
		done
	)
	state := map[string]int{}
	for _, root := range g.nodes {
		if state[root] != unseen {
			continue
		}
		type frame struct {
			node  string
			succs []string
			next  int
		}
		stack := []*frame{{node: root, succs: sortedKeys(g.eager[root])}}
		state[root] = open
		for len(stack) > 0 {
			top := stack[len(stack)-1]
			if top.next == len(top.succs) {
				state[top.node] = done
				stack = stack[:len(stack)-1]
				continue
			}
			w := top.succs[top.next]
			top.next++
			switch state[w] {
			case open:
				delete(g.eager[top.node], w)
				g.edge(top.node, w, pyscan.Deferred)
			case unseen:
				state[w] = open
				stack = append(stack, &frame{node: w, succs: sortedKeys(g.eager[w])})
			}
		}
	}
}

func (g *graph) bundles() (map[string]int, []Bundle) {
	index, low := map[string]int{}, map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var comps [][]string
	counter := 0
	succs := func(n string) []string {
		out := sortedKeys(g.eager[n])
		return append(out, sortedKeys(g.lazy[n])...)
	}
	for _, s := range g.nodes {
		if _, seen := index[s]; seen {
			continue
		}
		type frame struct {
			node  string
			succs []string
			next  int
		}
		work := []*frame{{node: s, succs: succs(s)}}
		index[s], low[s] = counter, counter
		counter++
		stack = append(stack, s)
		onStack[s] = true
		for len(work) > 0 {
			top := work[len(work)-1]
			if top.next < len(top.succs) {
				w := top.succs[top.next]
				top.next++
				if _, seen := index[w]; !seen {
					index[w], low[w] = counter, counter
					counter++
					stack = append(stack, w)
					onStack[w] = true
					work = append(work, &frame{node: w, succs: succs(w)})
				} else if onStack[w] && index[w] < low[top.node] {
					low[top.node] = index[w]
				}
				continue
			}
			work = work[:len(work)-1]
			if len(work) > 0 && low[top.node] < low[work[len(work)-1].node] {
				low[work[len(work)-1].node] = low[top.node]
			}
			if low[top.node] == index[top.node] {
				var comp []string
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[w] = false
					comp = append(comp, w)
					if w == top.node {
						break
					}
				}
				if len(comp) > 1 {
					sort.Strings(comp)
					comps = append(comps, comp)
				}
			}
		}
	}
	sort.Slice(comps, func(i, j int) bool { return comps[i][0] < comps[j][0] })
	replacer := strings.NewReplacer("/", "_", ".", "_", "-", "_")
	baseNames := make([]string, len(comps))
	baseCounts := map[string]int{}
	for i, comp := range comps {
		base := "cycle_" + replacer.Replace(strings.TrimSuffix(comp[0], ".py"))
		baseNames[i] = base
		baseCounts[base]++
	}
	bundleOf := map[string]int{}
	bundles := make([]Bundle, 0, len(comps))
	for i, comp := range comps {
		name := baseNames[i]
		if baseCounts[name] > 1 {
			sum := sha256.Sum256([]byte(comp[0]))
			name = fmt.Sprintf("%s_%x", name, sum[:4])
		}
		bundles = append(bundles, Bundle{Name: name, Members: comp})
		for _, m := range comp {
			bundleOf[m] = i
		}
	}
	return bundleOf, bundles
}

func (g *graph) lazyEntries(p string, bundleOf map[string]int, bundles []Bundle) []string {
	if len(g.lazy[p]) == 0 && len(g.strings[p]) == 0 {
		return nil
	}
	eagerReach := reach(p, g.eager)
	entries := map[string]bool{}
	seen := map[string]bool{p: true}
	queue := []string{p}
	visit := func(edges set) {
		for w := range edges {
			entry := w
			if b, ok := bundleOf[w]; ok {
				entry = bundles[b].Name
			}
			if !eagerReach[w] {
				entries[entry] = true
			}
			if !seen[w] {
				seen[w] = true
				queue = append(queue, w)
			}
		}
	}
	for len(queue) > 0 {
		v := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		visit(g.lazy[v])
		visit(g.strings[v])
		for w := range g.eager[v] {
			if !seen[w] {
				seen[w] = true
				queue = append(queue, w)
			}
		}
	}
	out := make([]string, 0, len(entries))
	for e := range entries {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

func packageData(root, p string, refs []string, pyDirs map[string]bool, pkgCache map[string]string, exports map[string]map[string]bool) ([]string, []string) {
	if len(refs) == 0 {
		return nil, nil
	}
	pkg := packageOf(root, Dir(p), pyDirs, pkgCache)
	own := map[string]bool{}
	owners := map[string]bool{}
	for _, ref := range refs {
		target := path.Clean(path.Join(Dir(p), ref))
		if root := strings.TrimPrefix(ref, "//"); root != ref {
			target = path.Clean(root)
		}
		if strings.HasPrefix(target, "../") || target == ".." {
			continue
		}
		if info, err := os.Stat(filepath.Join(root, target)); err != nil || info.IsDir() {
			continue
		}
		owner := packageOf(root, Dir(target), pyDirs, pkgCache)
		rel := target
		if owner != "" && owner != "." {
			rel = strings.TrimPrefix(target, owner+"/")
		}
		if owner == pkg {
			own[rel] = true
			continue
		}
		if exports[owner] == nil {
			exports[owner] = map[string]bool{}
		}
		exports[owner][rel] = true
		owners[owner] = true
	}
	return sortedKeys(own), sortedKeys(owners)
}

func packageOf(root, dir string, pyDirs map[string]bool, cache map[string]string) string {
	var visited []string
	found := ""
	for d := dir; ; d = Dir(d) {
		if pkg, ok := cache[d]; ok {
			found = pkg
			break
		}
		visited = append(visited, d)
		if pyDirs[d] {
			found = d
			break
		}
		hasBuild := false
		for _, name := range []string{"BUILD.bazel", "BUILD"} {
			if _, err := os.Stat(filepath.Join(root, d, name)); err == nil {
				hasBuild = true
				break
			}
		}
		if hasBuild {
			found = d
			break
		}
		if d == "." || d == "" {
			found = ""
			break
		}
	}
	for _, d := range visited {
		cache[d] = found
	}
	return found
}

func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if d == "." || strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}

func reach(from string, adj map[string]set) map[string]bool {
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		v := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for w := range adj[v] {
			if !seen[w] {
				seen[w] = true
				queue = append(queue, w)
			}
		}
	}
	return seen
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Dir is the Bazel package of a repository-relative file.
func Dir(p string) string {
	d := path.Dir(p)
	if d == "." {
		return ""
	}
	return d
}
