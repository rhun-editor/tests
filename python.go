package main

// The Python adapter. Items: the project (pyroot:), its test files (py:REL), their tests and test
// classes (py:REL::Class::test_name, pytest's node ids). Tests come from reading the files
// (test_*.py and *_test.py): functions named test*, classes named Test* or deriving from a TestCase,
// their test* methods. A run is one `python -m pytest` (results from its JUnit XML report) or one
// `python -m unittest -v` (results from its report on standard error), with the project's .venv or
// venv interpreter when it has one. Debug starts the Debug extension's debugpy on the same command.

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rhun-editor/extension-protocol/go/rhunext"
)

type pyAdapter struct {
	mu       sync.Mutex
	root     string              // the project folder, "" before roots
	files    []string            // test files, relative to the project (slashes)
	groups   map[string]*pyGroup // the Python projects in it, by folder (relative, "." the project)
	resolved map[string]bool     // files whose tests were given
	listed   map[string]bool     // groups whose files were given
	params   map[string]bool     // parametrized cases given (they come from runs)
}

// pyGroup is one Python project: the folder its tests run in (its interpreter, its configuration)
type pyGroup struct {
	rel, dir string
	files    []string // relative to the project
}

// local: a file of the group relative to its folder
func (g *pyGroup) local(file string) string {
	if g.rel == "." {
		return file
	}
	return strings.TrimPrefix(file, g.rel+"/")
}

// pyMarkers: a folder with one of these is a Python project's (its tests run there)
var pyMarkers = []string{"pyproject.toml", "setup.py", "setup.cfg", "pytest.ini", "tox.ini", "conftest.py",
	"requirements.txt", ".venv", "venv"}

// pyRootOf: the nearest folder above the file (within the project) with a marker, else the project
func pyRootOf(project, file string) string {
	dir := filepath.Dir(filepath.Join(project, filepath.FromSlash(file)))
	for {
		for _, m := range pyMarkers {
			if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
				rel, _ := filepath.Rel(project, dir)
				return filepath.ToSlash(rel)
			}
		}
		if dir == project || dir == filepath.Dir(dir) || !strings.HasPrefix(dir, project) {
			return "."
		}
		dir = filepath.Dir(dir)
	}
}

func newPyAdapter() *pyAdapter { return &pyAdapter{resolved: map[string]bool{}} }

func (p *pyAdapter) owns(id string) bool {
	return strings.HasPrefix(id, "py:") || strings.HasPrefix(id, "pyroot:")
}

// pySkip: folders never searched for tests (virtual environments, caches, dependencies)
func pySkip(path, name string) bool {
	if strings.HasPrefix(name, ".") || name == "node_modules" || name == "__pycache__" || name == "site-packages" ||
		name == "build" || name == "dist" || strings.HasSuffix(name, ".egg-info") {
		return true
	}
	_, err := os.Stat(filepath.Join(path, "pyvenv.cfg"))
	return err == nil
}

func isPyTestFile(name string) bool {
	return strings.HasSuffix(name, ".py") && (strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py"))
}

func (p *pyAdapter) roots(project string) []rhunext.TestItem {
	var files []string
	filepath.WalkDir(project, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != project && pySkip(path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if isPyTestFile(d.Name()) && len(files) < 2000 {
			rel, _ := filepath.Rel(project, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	groups := map[string]*pyGroup{}
	var rels []string
	for _, f := range files {
		rel := pyRootOf(project, f)
		g := groups[rel]
		if g == nil {
			g = &pyGroup{rel: rel, dir: filepath.Join(project, filepath.FromSlash(rel))}
			groups[rel] = g
			rels = append(rels, rel)
		}
		g.files = append(g.files, f)
	}
	sort.Strings(rels)
	p.mu.Lock()
	p.root, p.files, p.groups = project, files, groups
	p.mu.Unlock()
	var items []rhunext.TestItem
	for _, rel := range rels {
		g := groups[rel]
		// the root's folder: rhun resolves it when one of its files is open (its gutter icons)
		items = append(items, rhunext.TestItem{ID: "pyroot:" + rel, Label: "Python: " + filepath.Base(g.dir),
			Kind: rhunext.TestGroup, Lazy: true, Desc: p.runnerName(nil, g), Path: wire(g.dir)})
	}
	return items
}

// group: the group of a pyroot: or py: id
func (p *pyAdapter) group(id string) *pyGroup {
	p.mu.Lock()
	defer p.mu.Unlock()
	if rel, ok := strings.CutPrefix(id, "pyroot:"); ok {
		return p.groups[rel]
	}
	file, _, _ := strings.Cut(strings.TrimPrefix(id, "py:"), "::")
	for _, g := range p.groups {
		for _, f := range g.files {
			if f == file {
				return g
			}
		}
	}
	return nil
}

func (p *pyAdapter) resolve(id string) ([]rhunext.TestItem, error) {
	p.mu.Lock()
	root := p.root
	p.mu.Unlock()
	if root == "" {
		return nil, &rhunext.Error{Code: "refused", Text: "no Python tests"}
	}
	if strings.HasPrefix(id, "pyroot:") {
		g := p.group(id)
		if g == nil {
			return nil, &rhunext.Error{Code: "refused", Text: "unknown Python project"}
		}
		p.mu.Lock()
		if p.listed == nil {
			p.listed = map[string]bool{}
		}
		p.listed[g.rel] = true
		p.mu.Unlock()
		return p.fileItems(g), nil
	}
	rel := strings.TrimPrefix(id, "py:")
	file, rest, isClass := strings.Cut(rel, "::")
	top, methods, err := pyTests(root, file)
	if err != nil {
		return nil, err
	}
	if isClass { // a test class: its methods
		return methods["py:"+file+"::"+rest], nil
	}
	p.mu.Lock()
	p.resolved[file] = true
	p.mu.Unlock()
	return top, nil
}

var (
	rePyDef   = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+(test\w*)\s*\(`)
	rePyClass = regexp.MustCompile(`^(\s*)class\s+(\w+)\s*(\(([^)]*)\))?\s*:`)
)

// pyTests: the file's test functions and test classes in file order, and each class's methods (by its
//
//	id)
func pyTests(root, rel string) ([]rhunext.TestItem, map[string][]rhunext.TestItem, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	methods := map[string][]rhunext.TestItem{}
	lines := strings.Split(string(src), "\n")
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }
	// end: the last line of the block that starts at line i (with that indentation)
	end := func(i, ind int) int {
		last := i
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			if indent(lines[j]) <= ind {
				break
			}
			last = j
		}
		return last
	}
	rng := func(a, b int) *rhunext.Range {
		return &rhunext.Range{Start: rhunext.Pos{Line: a + 1, Col: 1}, End: rhunext.Pos{Line: b + 1, Col: len(lines[b]) + 1}}
	}
	var items []rhunext.TestItem
	var cls string // the test class the lines are in, at clsInd
	clsInd, clsEnd := -1, -1
	for i, line := range lines {
		if cls != "" && i > clsEnd {
			cls = ""
		}
		if m := rePyClass.FindStringSubmatch(line); m != nil && len(m[1]) == 0 {
			name, bases := m[2], m[4]
			if strings.HasPrefix(name, "Test") || strings.Contains(bases, "TestCase") {
				cls, clsInd, clsEnd = name, 0, end(i, 0)
				items = append(items, rhunext.TestItem{ID: "py:" + rel + "::" + name, Label: name, Kind: rhunext.TestSuite,
					Path: wire(path), Range: rng(i, clsEnd), Lazy: true})
			}
			continue
		}
		m := rePyDef.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ind := len(m[1])
		switch {
		case ind == 0:
			items = append(items, rhunext.TestItem{ID: "py:" + rel + "::" + m[2], Label: m[2], Kind: rhunext.TestCase,
				Path: wire(path), Range: rng(i, end(i, 0))})
		case cls != "" && ind > clsInd:
			cid := "py:" + rel + "::" + cls
			methods[cid] = append(methods[cid], rhunext.TestItem{ID: cid + "::" + m[2], Label: m[2],
				Kind: rhunext.TestCase, Path: wire(path), Range: rng(i, end(i, ind))})
		}
	}
	return items, methods, nil
}

func (p *pyAdapter) refresh(path string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.root == "" || !isPyTestFile(filepath.Base(path)) {
		return nil
	}
	rel, err := filepath.Rel(p.root, filepath.FromSlash(path))
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	rel = filepath.ToSlash(rel)
	if p.resolved[rel] {
		return []string{"py:" + rel}
	}
	return nil
}

// ---- the runner and the interpreter

// usesPytest: a pytest configuration, conftest.py, or pytest in the requirements or a test file
func (p *pyAdapter) usesPytest(g *pyGroup) bool {
	root := g.dir
	for _, f := range []string{"pytest.ini", "conftest.py"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			return true
		}
	}
	for f, needle := range map[string]string{"pyproject.toml": "pytest", "setup.cfg": "tool:pytest", "tox.ini": "[pytest]",
		"requirements.txt": "pytest", "requirements-dev.txt": "pytest", "requirements_dev.txt": "pytest", "dev-requirements.txt": "pytest"} {
		if b, err := os.ReadFile(filepath.Join(root, f)); err == nil && bytes.Contains(b, []byte(needle)) {
			return true
		}
	}
	for i, f := range g.files {
		if i >= 50 {
			break
		}
		if b, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(f))); err == nil && bytes.Contains(b, []byte("import pytest")) {
			return true
		}
	}
	return false
}

// runnerName: "pytest" or "unittest", as the setting says (auto: what the project uses)
func (p *pyAdapter) runnerName(x *ext, g *pyGroup) string {
	if x != nil {
		switch x.settings.String("python_runner", "auto") {
		case "pytest":
			return "pytest"
		case "unittest":
			return "unittest"
		}
	}
	if p.usesPytest(g) {
		return "pytest"
	}
	return "unittest"
}

// python: the group's virtual environment's interpreter (or the project's), else python3
func (p *pyAdapter) python(g *pyGroup) string {
	for _, dir := range []string{g.dir, p.root} {
		for _, v := range []string{".venv", "venv", "env"} {
			exe := filepath.Join(dir, v, "bin", "python")
			if _, err := os.Stat(exe); err == nil {
				return wire(exe)
			}
		}
	}
	return "python3"
}

// module: a file's module path for unittest ("tests/test_calc.py" -> "tests.test_calc")
func pyModule(rel string) string {
	return strings.ReplaceAll(strings.TrimSuffix(rel, ".py"), "/", ".")
}

// targets: the pytest node ids, or the unittest names, the group's ids ask for (none: everything),
//
//	relative to the group's folder
func (p *pyAdapter) targets(g *pyGroup, ids []string, pytest bool) []string {
	var out []string
	for _, id := range ids {
		if strings.HasPrefix(id, "pyroot:") {
			return nil
		}
		file, rest, _ := strings.Cut(strings.TrimPrefix(id, "py:"), "::")
		rel := g.local(file)
		if rest != "" {
			rel += "::" + rest
		}
		if pytest {
			out = append(out, rel)
			continue
		}
		parts := strings.Split(rel, "::")
		out = append(out, strings.Join(append([]string{pyModule(parts[0])}, parts[1:]...), "."))
	}
	return out
}

// fileItems: a group's test files as items
func (p *pyAdapter) fileItems(g *pyGroup) []rhunext.TestItem {
	var items []rhunext.TestItem
	for _, f := range g.files {
		items = append(items, rhunext.TestItem{ID: "py:" + f, Label: g.local(f), Kind: rhunext.TestFile, Lazy: true,
			Path: wire(filepath.Join(p.root, filepath.FromSlash(f)))})
	}
	return items
}

// publish: the files a run reports on that nobody expanded yet, with their tests (and the files of
// groups nobody expanded)
func (p *pyAdapter) publish(rep *rhunext.TestReporter) {
	p.mu.Lock()
	if p.listed == nil {
		p.listed = map[string]bool{}
	}
	var groups []*pyGroup
	for rel, g := range p.groups {
		if !p.listed[rel] {
			p.listed[rel] = true
			groups = append(groups, g)
		}
	}
	p.mu.Unlock()
	for _, g := range groups {
		if items := p.fileItems(g); len(items) > 0 {
			rep.AddItems("pyroot:"+g.rel, items...)
		}
	}
	p.mu.Lock()
	root, files := p.root, append([]string(nil), p.files...)
	var todo []string
	for _, f := range files {
		if !p.resolved[f] {
			todo = append(todo, f)
			p.resolved[f] = true
		}
	}
	p.mu.Unlock()
	for _, f := range todo {
		top, methods, err := pyTests(root, f)
		if err != nil || len(top) == 0 {
			continue
		}
		rep.AddItems("py:"+f, top...)
		for _, it := range top {
			if ms := methods[it.ID]; len(ms) > 0 {
				rep.AddItems(it.ID, ms...)
			}
		}
	}
}

// ---- runs

// jobs: each group with the ids it holds (none: every group, all of its tests)
func (p *pyAdapter) jobs(ids []string) ([]*pyGroup, map[*pyGroup][]string) {
	byGroup := map[*pyGroup][]string{}
	var order []*pyGroup
	if len(ids) == 0 {
		p.mu.Lock()
		var rels []string
		for rel := range p.groups {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		for _, rel := range rels {
			order = append(order, p.groups[rel])
		}
		p.mu.Unlock()
		return order, byGroup
	}
	for _, id := range ids {
		g := p.group(id)
		if g == nil {
			continue
		}
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], id)
	}
	return order, byGroup
}

func (p *pyAdapter) run(x *ext, r rhunext.TestRun, ids []string, rep *rhunext.TestReporter) error {
	groups, byGroup := p.jobs(ids)
	if len(groups) == 0 {
		return errNothing
	}
	p.publish(rep)
	st := x.runState(r.Run)
	for _, g := range groups {
		if st.isCancelled() {
			break
		}
		gids := byGroup[g]
		pytest := p.runnerName(x, g) == "pytest"
		targets := p.targets(g, gids, pytest)
		if len(gids) == 0 {
			gids = []string{"pyroot:" + g.rel}
		}
		started(rep, gids)
		rep.Flush()
		if r.Profile == "coverage" {
			rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration, Output: []byte("Coverage is not collected for Python tests yet: the tests run without it\n")})
		}
		var err error
		if pytest {
			err = p.runPytest(x, r, g, targets, rep)
		} else {
			err = p.runUnittest(x, r, g, targets, rep)
		}
		if err != nil {
			rep.Add(rhunext.TestResult{State: rhunext.TestErrored, Duration: rhunext.NoDuration,
				Messages: []rhunext.TestMessage{{Text: err.Error()}}})
		}
	}
	return nil
}

func stateFile(name string) string {
	state := os.Getenv("RHUN_STATE")
	if state == "" {
		state = os.TempDir()
	}
	os.MkdirAll(state, 0o700)
	return filepath.Join(state, name)
}

func (p *pyAdapter) runPytest(x *ext, r rhunext.TestRun, g *pyGroup, targets []string, rep *rhunext.TestReporter) error {
	report := stateFile(fmt.Sprintf("pytest-run%d.xml", r.Run))
	os.Remove(report)
	args := []string{"-m", "pytest", "-p", "no:cacheprovider", "-o", "junit_family=xunit1", "--junitxml=" + report, "-q", "-rN"}
	args = append(args, x.flags("pytest_flags")...)
	args = append(args, targets...)
	proc, err := x.e.TestExec(r.Run, rhunext.TestCommand{Program: p.python(g), Dir: wire(g.dir), Args: args})
	if err != nil {
		return fmt.Errorf("pytest: %v", err)
	}
	out, errText := drain(proc)
	defer os.Remove(report)
	b, err := os.ReadFile(report)
	if err != nil {
		text := strings.TrimSpace(string(errText) + "\n" + string(out))
		if strings.Contains(text, "No module named pytest") {
			text = "pytest is not installed in " + p.python(g) + " (pip install pytest, or set the Python test runner to unittest)\n\n" + text
		}
		return fmt.Errorf("%s", lastLines(text, 30))
	}
	p.junit(g, b, rep)
	if len(out) > 0 {
		rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration, Output: out})
	}
	return nil
}

// drain reads the process's standard output and error to their ends
func drain(proc *rhunext.TestProcess) ([]byte, []byte) {
	errText := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(proc.Stderr); errText <- b }()
	out, _ := io.ReadAll(proc.Stdout)
	return out, <-errText
}

type junitReport struct {
	Suites []junitSuite `xml:"testsuite"`
	Cases  []junitCase  `xml:"testcase"`
}

type junitSuite struct {
	Cases []junitCase `xml:"testcase"`
}

type junitCase struct {
	Class   string     `xml:"classname,attr"`
	Name    string     `xml:"name,attr"`
	File    string     `xml:"file,attr"`
	Line    string     `xml:"line,attr"`
	Time    string     `xml:"time,attr"`
	Failure *junitText `xml:"failure"`
	Error   *junitText `xml:"error"`
	Skipped *junitText `xml:"skipped"`
	Out     string     `xml:"system-out"`
	Err     string     `xml:"system-err"`
}

type junitText struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

var reAssertEq = regexp.MustCompile(`assert (.+?) == (.+)$`)

// junit: pytest's report (xunit1: each case's file and line, relative to the group's folder) as results
func (p *pyAdapter) junit(g *pyGroup, b []byte, rep *rhunext.TestReporter) {
	root := p.root
	var rpt junitReport
	if err := xml.Unmarshal(b, &rpt); err != nil {
		var s junitSuite
		if xml.Unmarshal(b, &s) == nil {
			rpt.Cases = s.Cases
		}
	}
	cases := rpt.Cases
	for _, s := range rpt.Suites {
		cases = append(cases, s.Cases...)
	}
	for _, c := range cases {
		local := filepath.ToSlash(c.File)
		if local == "" {
			continue
		}
		mod := pyModule(local)
		rel := local
		if g.rel != "." {
			rel = g.rel + "/" + local
		}
		id := "py:" + rel
		if cls := strings.TrimPrefix(strings.TrimPrefix(c.Class, mod), "."); cls != "" && cls != c.Class {
			id += "::" + strings.ReplaceAll(cls, ".", "::")
		}
		name, param := c.Name, ""
		if i := strings.IndexByte(name, '['); i > 0 {
			name, param = name[:i], name[i:]
		}
		id += "::" + name
		if param != "" { // a parametrized case: a child of its test (given once)
			p.mu.Lock()
			if p.params == nil {
				p.params = map[string]bool{}
			}
			seen := p.params[id+param]
			p.params[id+param] = true
			p.mu.Unlock()
			if !seen {
				rep.AddItems(id, rhunext.TestItem{ID: id + param, Label: param, Kind: rhunext.TestCase})
			}
			id += param
		}
		res := rhunext.TestResult{Item: id, State: rhunext.TestPassed, Duration: rhunext.NoDuration}
		if t, err := strconv.ParseFloat(c.Time, 64); err == nil {
			res.Duration = time.Duration(t * float64(time.Second))
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		switch {
		case c.Failure != nil:
			res.State = rhunext.TestFailed
			res.Messages = []rhunext.TestMessage{pyMessage(c.Failure, path, rel)}
		case c.Error != nil:
			res.State = rhunext.TestErrored
			res.Messages = []rhunext.TestMessage{pyMessage(c.Error, path, rel)}
		case c.Skipped != nil:
			res.State = rhunext.TestSkipped
		}
		if out := strings.TrimSpace(c.Out + "\n" + c.Err); out != "" {
			res.Output = []byte(out + "\n")
		}
		rep.Add(res)
	}
}

var rePyPlace = regexp.MustCompile(`(?m)^(\S+\.py):(\d+):`)

// pyMessage: the failure's message with its place in the test file (the traceback's last line in it)
// and, for an `assert a == b`, the values
func pyMessage(t *junitText, path, rel string) rhunext.TestMessage {
	text := strings.TrimSpace(t.Message)
	if body := strings.TrimSpace(t.Text); body != "" {
		text += "\n\n" + body
	}
	m := rhunext.TestMessage{Text: text}
	for _, place := range rePyPlace.FindAllStringSubmatch(t.Text, -1) {
		if strings.HasSuffix(filepath.ToSlash(place[1]), rel) || filepath.Base(place[1]) == filepath.Base(rel) {
			line, _ := strconv.Atoi(place[2])
			m.Path = wire(path)
			m.Range = &rhunext.Range{Start: rhunext.Pos{Line: line, Col: 1}, End: rhunext.Pos{Line: line, Col: 1}}
		}
	}
	first := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(t.Message), "AssertionError: "), "\n", 2)[0]
	if v := reAssertEq.FindStringSubmatch(first); v != nil {
		actual, expected := strings.TrimSpace(v[1]), strings.TrimSpace(v[2])
		m.Actual, m.Expected = &actual, &expected
	}
	return m
}

var (
	reUnitLine  = regexp.MustCompile(`^(\w+) \(([\w.]+)\)\s*\.\.\. (ok|FAIL|ERROR|skipped.*|expected failure|unexpected success)\s*$`)
	reUnitBlock = regexp.MustCompile(`^(FAIL|ERROR): (\w+) \(([\w.]+)\)`)
)

func (p *pyAdapter) runUnittest(x *ext, r rhunext.TestRun, g *pyGroup, targets []string, rep *rhunext.TestReporter) error {
	root := p.root
	args := []string{"-m", "unittest", "-v"}
	if len(targets) == 0 {
		args = append(args, "discover", "-s", ".", "-p", "*test*.py", "-t", ".")
	}
	args = append(args, targets...)
	proc, err := x.e.TestExec(r.Run, rhunext.TestCommand{Program: p.python(g), Dir: wire(g.dir), Args: args})
	if err != nil {
		return fmt.Errorf("unittest: %v", err)
	}
	out, errText := drain(proc)
	files := g.files
	// a dotted name: the file whose module begins it, then the class and the test
	idOf := func(name, dotted string) string {
		dotted = strings.TrimSuffix(dotted, "."+name) // 3.11 and later repeat the test's name
		for _, f := range files {
			mod := pyModule(g.local(f))
			if dotted == mod {
				return "py:" + f + "::" + name
			}
			if strings.HasPrefix(dotted, mod+".") {
				return "py:" + f + "::" + strings.ReplaceAll(strings.TrimPrefix(dotted, mod+"."), ".", "::") + "::" + name
			}
		}
		return ""
	}
	results := map[string]*rhunext.TestResult{}
	var order []string
	sc := bufio.NewScanner(bytes.NewReader(errText))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	for _, l := range lines {
		m := reUnitLine.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		id := idOf(m[1], m[2])
		if id == "" {
			continue
		}
		res := &rhunext.TestResult{Item: id, State: rhunext.TestPassed, Duration: rhunext.NoDuration}
		switch {
		case m[3] == "FAIL" || m[3] == "unexpected success":
			res.State = rhunext.TestFailed
		case m[3] == "ERROR":
			res.State = rhunext.TestErrored
		case strings.HasPrefix(m[3], "skipped"):
			res.State = rhunext.TestSkipped
		}
		results[id] = res
		order = append(order, id)
	}
	// the failures' tracebacks, between the ===== lines
	for i := 0; i < len(lines); i++ {
		m := reUnitBlock.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		id := idOf(m[2], m[3])
		var body []string
		for j := i + 2; j < len(lines); j++ {
			if strings.HasPrefix(lines[j], "======") || strings.HasPrefix(lines[j], "Ran ") {
				break
			}
			if strings.HasPrefix(lines[j], "------") && j+1 < len(lines) && strings.HasPrefix(lines[j+1], "Ran ") {
				break
			}
			body = append(body, lines[j])
		}
		if res := results[id]; res != nil {
			text := strings.TrimSpace(strings.Join(body, "\n"))
			last := text
			if k := strings.LastIndex(text, "\n"); k >= 0 {
				last = text[k+1:]
			}
			rel := strings.SplitN(strings.TrimPrefix(id, "py:"), "::", 2)[0]
			res.Messages = []rhunext.TestMessage{pyMessage(&junitText{Message: last, Text: text},
				filepath.Join(root, filepath.FromSlash(rel)), rel)}
			res.Messages[0].Text = text
		}
	}
	for _, id := range order {
		rep.Add(*results[id])
	}
	if len(order) == 0 {
		return fmt.Errorf("%s", lastLines(strings.TrimSpace(string(errText)+"\n"+string(out)), 30))
	}
	if len(out) > 0 {
		rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration, Output: out})
	}
	return nil
}

// ---- debug: the Debug extension's debugpy on the runner's command

func (p *pyAdapter) debug(x *ext, r rhunext.TestRun, ids []string, rep *rhunext.TestReporter) error {
	groups, byGroup := p.jobs(ids)
	if len(groups) == 0 {
		return errNothing
	}
	p.publish(rep)
	g := groups[0] // one session: the first project's tests
	ids = byGroup[g]
	pytest := p.runnerName(x, g) == "pytest"
	targets := p.targets(g, ids, pytest)
	var cfg rhunext.DebugConfig
	cfg.Set("type", rhunext.DebugStr("python"))
	cfg.Set("request", rhunext.DebugStr("launch"))
	cfg.Set("python", rhunext.DebugStr(p.python(g)))
	cfg.Set("cwd", rhunext.DebugStr(wire(g.dir)))
	cfg.Set("console", rhunext.DebugStr("internalConsole"))
	cfg.Set("justMyCode", rhunext.DebugBoolean(false))
	if pytest {
		cfg.Set("module", rhunext.DebugStr("pytest"))
		args := append([]string{"-p", "no:cacheprovider", "-q"}, x.flags("pytest_flags")...)
		cfg.SetList("args", append(args, targets...))
	} else {
		cfg.Set("module", rhunext.DebugStr("unittest"))
		args := []string{"-v"}
		if len(targets) == 0 {
			args = append(args, "discover", "-s", ".", "-p", "*test*.py", "-t", ".")
		}
		cfg.SetList("args", append(args, targets...))
	}
	if len(ids) == 0 {
		ids = []string{"pyroot:" + g.rel}
	}
	started(rep, ids)
	rep.Flush()
	d, ok, err := x.debugSession(r, debugName(ids), cfg)
	if err != nil {
		return fmt.Errorf("debug: %v", err)
	}
	for _, res := range debugResults(ids, d, ok) {
		rep.Add(res)
	}
	return nil
}
