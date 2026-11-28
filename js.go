package main

// The JavaScript and TypeScript adapter. Items: a package that tests with Jest or Vitest
// (jspkg:REL, REL its folder in the project, "." the project), its test files (js:FILE, FILE relative
// to the project), their describe blocks and tests (js:FILE::outer > inner > test). Tests come from
// reading the files (*.test.* and *.spec.* with a js, jsx, ts, tsx, mjs, cjs, mts or cts extension, or
// any of those under __tests__): describe/it/test calls with a literal name, nested by their braces.
// A run is one `node jest.js --json` or `node vitest.mjs run --reporter=json` per package (results
// from its JSON report); Debug starts the Debug extension's js-debug on the same program, in band.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rhun-editor/extension-protocol/go/rhunext"
)

type jsPkg struct {
	rel    string // its folder, relative to the project ("." the project)
	dir    string
	runner string // "jest" or "vitest"
	bin    string // the runner's script: node_modules/jest/bin/jest.js, node_modules/vitest/vitest.mjs
	files  []string
}

type jsAdapter struct {
	mu       sync.Mutex
	project  string
	pkgs     map[string]*jsPkg // by rel
	resolved map[string]bool   // files whose tests were given
	listed   map[string]bool   // packages whose files were given
}

func newJSAdapter() *jsAdapter {
	return &jsAdapter{pkgs: map[string]*jsPkg{}, resolved: map[string]bool{}}
}

func (a *jsAdapter) owns(id string) bool {
	return strings.HasPrefix(id, "js:") || strings.HasPrefix(id, "jspkg:")
}

var reJSTestFile = regexp.MustCompile(`\.(test|spec)\.(js|jsx|ts|tsx|mjs|cjs|mts|cts)$`)
var reJSExt = regexp.MustCompile(`\.(js|jsx|ts|tsx|mjs|cjs|mts|cts)$`)

func isJSTestFile(path string) bool {
	name := filepath.Base(path)
	if reJSTestFile.MatchString(name) {
		return true
	}
	return reJSExt.MatchString(name) && strings.Contains(filepath.ToSlash(path), "/__tests__/")
}

// runnerOf: "vitest" or "jest" from the package's manifest and config files, "" for neither; the
// runner's script found in node_modules here or in a folder above (a workspace's)
func runnerOf(dir, project string) (string, string) {
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", ""
	}
	has := func(globs ...string) bool {
		for _, g := range globs {
			if m, _ := filepath.Glob(filepath.Join(dir, g)); len(m) > 0 {
				return true
			}
		}
		return false
	}
	runner := ""
	switch {
	case has("vitest.config.*", "vitest.workspace.*") || strings.Contains(string(b), `"vitest"`):
		runner = "vitest"
	case has("jest.config.*") || strings.Contains(string(b), `"jest"`):
		runner = "jest"
	default:
		return "", ""
	}
	script := map[string]string{"jest": "node_modules/jest/bin/jest.js", "vitest": "node_modules/vitest/vitest.mjs"}[runner]
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, script)); err == nil {
			return runner, filepath.Join(d, script)
		}
		if d == project || d == filepath.Dir(d) {
			break
		}
	}
	return runner, ""
}

func jsSkip(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "dist" || name == "build" ||
		name == "coverage" || name == "out"
}

func (a *jsAdapter) roots(project string) []rhunext.TestItem {
	var items []rhunext.TestItem
	pkgs := map[string]*jsPkg{}
	for _, dir := range walk(project, "package.json", 200) {
		runner, bin := runnerOf(dir, project)
		if runner == "" {
			continue
		}
		rel, _ := filepath.Rel(project, dir)
		rel = filepath.ToSlash(rel)
		p := &jsPkg{rel: rel, dir: dir, runner: runner, bin: bin}
		pkgs[rel] = p
	}
	// each test file belongs to the deepest package holding it
	filepath.WalkDir(project, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != project && jsSkip(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !isJSTestFile(path) {
			return nil
		}
		rel, _ := filepath.Rel(project, path)
		rel = filepath.ToSlash(rel)
		var best *jsPkg
		for _, p := range pkgs {
			if p.rel == "." || strings.HasPrefix(rel, p.rel+"/") {
				if best == nil || len(p.rel) > len(best.rel) || best.rel == "." {
					best = p
				}
			}
		}
		if best != nil && len(best.files) < 2000 {
			best.files = append(best.files, rel)
		}
		return nil
	})
	var rels []string
	for rel, p := range pkgs {
		if len(p.files) > 0 {
			sort.Strings(p.files)
			rels = append(rels, rel)
		}
	}
	sort.Strings(rels)
	a.mu.Lock()
	a.project, a.pkgs = project, pkgs
	a.mu.Unlock()
	for _, rel := range rels {
		p := pkgs[rel]
		name := filepath.Base(p.dir)
		desc := p.runner
		if p.bin == "" {
			desc += " (not installed: npm install)"
		}
		items = append(items, rhunext.TestItem{ID: "jspkg:" + rel, Label: "JS: " + name, Kind: rhunext.TestGroup,
			Lazy: true, Desc: desc, Path: wire(filepath.Join(p.dir, "package.json"))})
	}
	return items
}

func (a *jsAdapter) pkgOf(rel string) *jsPkg {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pkgs {
		for _, f := range p.files {
			if f == rel {
				return p
			}
		}
	}
	return nil
}

func (a *jsAdapter) resolve(id string) ([]rhunext.TestItem, error) {
	a.mu.Lock()
	project := a.project
	a.mu.Unlock()
	if strings.HasPrefix(id, "jspkg:") {
		a.mu.Lock()
		p := a.pkgs[strings.TrimPrefix(id, "jspkg:")]
		a.mu.Unlock()
		if p == nil {
			return nil, &rhunext.Error{Code: "refused", Text: "unknown package"}
		}
		a.mu.Lock()
		if a.listed == nil {
			a.listed = map[string]bool{}
		}
		a.listed[p.rel] = true
		a.mu.Unlock()
		return a.fileItems(project, p), nil
	}
	rel := strings.TrimPrefix(id, "js:")
	file, inner, isBlock := strings.Cut(rel, "::")
	top, kids, err := jsTests(project, file)
	if err != nil {
		return nil, err
	}
	if isBlock {
		return kids["js:"+file+"::"+inner], nil
	}
	a.mu.Lock()
	a.resolved[file] = true
	a.mu.Unlock()
	return top, nil
}

// reJSCall: describe/it/test (with .only, .skip, .concurrent, .each(...) after) and a literal name
var reJSCall = regexp.MustCompile(`\b(describe|it|test)(?:\.(?:only|skip|concurrent|todo|failing))*(?:\.each\s*(?:\([^)]*\)|` + "`[^`]*`" + `))?\s*\(\s*(?:'((?:\\.|[^'\\])*)'|"((?:\\.|[^"\\])*)"|` + "`((?:\\\\.|[^`\\\\])*)`" + `)`)

// jsTests: the file's top blocks and tests, and each block's children (by its id); the nesting
// follows the braces, counted outside strings and comments well enough for test files
func jsTests(project, rel string) ([]rhunext.TestItem, map[string][]rhunext.TestItem, error) {
	path := filepath.Join(project, filepath.FromSlash(rel))
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	lines := strings.Split(string(src), "\n")
	type open struct {
		id    string
		depth int // the brace depth inside it
		start int
	}
	var stack []open
	var top []rhunext.TestItem
	kids := map[string][]rhunext.TestItem{}
	where := map[string]int{} // an item's index in its list, to set its end when its block closes
	parentOf := map[string]string{}
	depth := 0
	add := func(parent string, it rhunext.TestItem) {
		parentOf[it.ID] = parent
		if parent == "" {
			where[it.ID] = len(top)
			top = append(top, it)
		} else {
			where[it.ID] = len(kids[parent])
			kids[parent] = append(kids[parent], it)
		}
	}
	setEnd := func(id string, line int) {
		parent := parentOf[id]
		list := top
		if parent != "" {
			list = kids[parent]
		}
		if i, ok := where[id]; ok && i < len(list) && list[i].Range != nil {
			list[i].Range.End = rhunext.Pos{Line: line + 1, Col: len(lines[line]) + 1}
		}
	}
	for i, line := range lines {
		code := stripJSNoise(line)
		for _, m := range reJSCall.FindAllStringSubmatchIndex(line, -1) {
			kind, name := line[m[2]:m[3]], ""
			for g := 4; g+1 < len(m); g += 2 { // the name in whichever quotes
				if m[g] >= 0 {
					name = line[m[g]:m[g+1]]
					break
				}
			}
			parent, prefix := "", "js:"+rel+"::"
			if n := len(stack); n > 0 {
				parent = stack[n-1].id
				prefix = parent + " > "
			}
			id := prefix + name
			it := rhunext.TestItem{ID: id, Label: name, Path: wire(path),
				Range: &rhunext.Range{Start: rhunext.Pos{Line: i + 1, Col: m[0] + 1}, End: rhunext.Pos{Line: i + 1, Col: len(line) + 1}}}
			if kind == "describe" {
				it.Kind, it.Lazy = rhunext.TestSuite, true
				add(parent, it)
				stack = append(stack, open{id: id, depth: depth + 1, start: i})
			} else {
				it.Kind = rhunext.TestCase
				add(parent, it)
			}
		}
		depth += strings.Count(code, "{") - strings.Count(code, "}")
		for len(stack) > 0 && depth < stack[len(stack)-1].depth {
			setEnd(stack[len(stack)-1].id, i)
			stack = stack[:len(stack)-1]
		}
	}
	return top, kids, nil
}

var reJSStrings = regexp.MustCompile("'(?:\\\\.|[^'\\\\])*'|\"(?:\\\\.|[^\"\\\\])*\"|`(?:\\\\.|[^`\\\\])*`|//.*$")

// stripJSNoise: the line without its strings and line comment, so their braces do not count
func stripJSNoise(line string) string { return reJSStrings.ReplaceAllString(line, "") }

func (a *jsAdapter) refresh(path string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.project == "" || !isJSTestFile(path) {
		return nil
	}
	rel, err := filepath.Rel(a.project, filepath.FromSlash(path))
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	rel = filepath.ToSlash(rel)
	if a.resolved[rel] {
		return []string{"js:" + rel}
	}
	return nil
}

// ---- runs

// jsJob: one package's run: its files and, for one test or block, its name pattern
type jsJob struct {
	pkg     *jsPkg
	files   []string // relative to the package's folder; none: all of its tests
	pattern string   // -t: a regular expression of the full name
	ids     []string
}

func (a *jsAdapter) jobs(ids []string) []jsJob {
	a.mu.Lock()
	var rels []string
	for rel := range a.pkgs {
		if len(a.pkgs[rel].files) > 0 {
			rels = append(rels, rel)
		}
	}
	sort.Strings(rels)
	pkgs := a.pkgs
	a.mu.Unlock()
	if len(ids) == 0 {
		var out []jsJob
		for _, rel := range rels {
			out = append(out, jsJob{pkg: pkgs[rel], ids: []string{"jspkg:" + rel}})
		}
		return out
	}
	byPkg := map[*jsPkg]*jsJob{}
	var order []*jsPkg
	for _, id := range ids {
		var p *jsPkg
		var file, inner string
		if strings.HasPrefix(id, "jspkg:") {
			p = pkgs[strings.TrimPrefix(id, "jspkg:")]
		} else {
			file, inner, _ = strings.Cut(strings.TrimPrefix(id, "js:"), "::")
			p = a.pkgOf(file)
		}
		if p == nil {
			continue
		}
		j := byPkg[p]
		if j == nil {
			j = &jsJob{pkg: p}
			byPkg[p] = j
			order = append(order, p)
		}
		j.ids = append(j.ids, id)
		if file != "" {
			local := strings.TrimPrefix(file, p.rel+"/")
			if p.rel == "." {
				local = file
			}
			j.files = append(j.files, local)
			if inner != "" {
				// the test, or the block and every test in it: Jest joins the names with spaces,
				// Vitest (3 on) with " > "
				parts := strings.Split(inner, " > ")
				for i, s := range parts {
					parts[i] = regexp.QuoteMeta(s)
				}
				j.pattern = "^" + strings.Join(parts, "( > | )") + "( |$)"
			}
		}
	}
	var out []jsJob
	for _, p := range order {
		j := byPkg[p]
		if len(j.files) > 1 || len(j.ids) > 1 {
			j.pattern = "" // several: their files, all of their tests
		}
		out = append(out, *j)
	}
	return out
}

// selected: the test is one of the job's, or in a block that is
func (j jsJob) selected(id string) bool {
	for _, s := range j.ids {
		if id == s || strings.HasPrefix(id, s+" > ") {
			return true
		}
	}
	return false
}

// command: the runner's arguments for a run or a debug session; both write the JSON report to
// report (a debug session keeps the usual output too: it is what the Debug Console shows)
func (j jsJob) command(report string, debug bool) []string {
	var args []string
	if j.pkg.runner == "vitest" {
		args = []string{j.pkg.bin, "run"}
		if debug {
			args = append(args, "--no-file-parallelism", "--reporter=default", "--reporter=json", "--outputFile.json="+report)
		} else {
			args = append(args, "--reporter=json", "--outputFile="+report)
		}
	} else {
		args = []string{j.pkg.bin, "--ci", "--watchAll=false"}
		if debug {
			args = append(args, "--runInBand")
		}
		args = append(args, "--json", "--outputFile="+report, "--testLocationInResults")
	}
	args = append(args, j.files...)
	if j.pattern != "" {
		args = append(args, "-t", j.pattern)
	}
	return args
}

// fileItems: a package's test files as items
func (a *jsAdapter) fileItems(project string, p *jsPkg) []rhunext.TestItem {
	var items []rhunext.TestItem
	for _, f := range p.files {
		items = append(items, rhunext.TestItem{ID: "js:" + f, Label: strings.TrimPrefix(f, p.rel+"/"), Kind: rhunext.TestFile,
			Lazy: true, Path: wire(filepath.Join(project, filepath.FromSlash(f)))})
	}
	return items
}

// publish: the files a run reports on that nobody expanded yet, with their tests (and the package's
// files when nobody expanded it)
func (a *jsAdapter) publish(j jsJob, rep *rhunext.TestReporter) {
	a.mu.Lock()
	if a.listed == nil {
		a.listed = map[string]bool{}
	}
	if !a.listed[j.pkg.rel] {
		a.listed[j.pkg.rel] = true
		project := a.project
		a.mu.Unlock()
		rep.AddItems("jspkg:"+j.pkg.rel, a.fileItems(project, j.pkg)...)
		a.mu.Lock()
	}
	project := a.project
	var todo []string
	for _, f := range j.pkg.files {
		if !a.resolved[f] {
			todo = append(todo, f)
			a.resolved[f] = true
		}
	}
	a.mu.Unlock()
	for _, f := range todo {
		top, kids, err := jsTests(project, f)
		if err != nil || len(top) == 0 {
			continue
		}
		rep.AddItems("js:"+f, top...)
		var walkKids func(id string)
		walkKids = func(id string) {
			if ks := kids[id]; len(ks) > 0 {
				rep.AddItems(id, ks...)
				for _, k := range ks {
					walkKids(k.ID)
				}
			}
		}
		for _, it := range top {
			walkKids(it.ID)
		}
	}
}

func (a *jsAdapter) run(x *ext, r rhunext.TestRun, ids []string, rep *rhunext.TestReporter) error {
	jobs := a.jobs(ids)
	if len(jobs) == 0 {
		return errNothing
	}
	st := x.runState(r.Run)
	for _, j := range jobs {
		a.publish(j, rep)
	}
	for n, j := range jobs {
		if st.isCancelled() {
			break
		}
		started(rep, j.ids)
		rep.Flush()
		if j.pkg.bin == "" {
			rep.Add(rhunext.TestResult{State: rhunext.TestErrored, Duration: rhunext.NoDuration,
				Messages: []rhunext.TestMessage{{Text: j.pkg.runner + " is not installed in " + j.pkg.dir + ": run npm install"}}})
			continue
		}
		if r.Profile == "coverage" {
			rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration, Output: []byte("Coverage is not collected for JavaScript tests yet: the tests run without it\n")})
		}
		report := stateFile(fmt.Sprintf("js-run%d-%d.json", r.Run, n))
		os.Remove(report)
		proc, err := x.e.TestExec(r.Run, rhunext.TestCommand{Program: "node", Dir: wire(j.pkg.dir), Args: j.command(report, false),
			Env: []string{"CI=true", "FORCE_COLOR=0"}})
		if err != nil {
			return fmt.Errorf("%s: %v", j.pkg.runner, err)
		}
		out, errText := drain(proc)
		b, err := os.ReadFile(report)
		os.Remove(report)
		if err != nil {
			rep.Add(rhunext.TestResult{State: rhunext.TestErrored, Duration: rhunext.NoDuration,
				Messages: []rhunext.TestMessage{{Text: lastLines(strings.TrimSpace(string(errText)+"\n"+string(out)), 30)}}})
			continue
		}
		a.report(j, b, rep)
		if len(errText) > 0 {
			rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration, Output: stripANSI(errText)})
		}
	}
	return nil
}

// jsReport is the JSON both runners write (Vitest's json reporter keeps Jest's shape)
type jsReport struct {
	TestResults []struct {
		Name             string `json:"name"`
		Message          string `json:"message"`
		Status           string `json:"status"`
		AssertionResults []struct {
			Ancestors []string `json:"ancestorTitles"`
			Title     string   `json:"title"`
			Status    string   `json:"status"`
			Duration  *float64 `json:"duration"`
			Failures  []string `json:"failureMessages"`
			Location  *struct {
				Line, Column int
			} `json:"location"`
		} `json:"assertionResults"`
	} `json:"testResults"`
}

var reANSI = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func stripANSI(b []byte) []byte { return reANSI.ReplaceAll(b, nil) }

var (
	reJSExpected = regexp.MustCompile(`(?m)^\s*Expected:?\s+(.*)$`)
	reJSReceived = regexp.MustCompile(`(?m)^\s*Received:?\s+(.*)$`)
	reChai       = regexp.MustCompile(`(?m)expected (.+?) to (?:be|equal|deeply equal|strictly equal|eql) (.+?)(?:\s+//.*)?$`)
	reJSAt       = regexp.MustCompile(`\(?([^\s()]+):(\d+):(\d+)\)?`)
)

func (a *jsAdapter) report(j jsJob, b []byte, rep *rhunext.TestReporter) {
	var r jsReport
	if err := json.Unmarshal(b, &r); err != nil {
		rep.Add(rhunext.TestResult{State: rhunext.TestErrored, Duration: rhunext.NoDuration,
			Messages: []rhunext.TestMessage{{Text: "the runner's report does not read: " + err.Error()}}})
		return
	}
	a.mu.Lock()
	project := a.project
	a.mu.Unlock()
	known := map[string]bool{} // the items the files' reading gave
	realProject, _ := filepath.EvalSymlinks(project)
	for _, f := range r.TestResults {
		rel, err := filepath.Rel(project, filepath.FromSlash(f.Name))
		if err != nil || strings.HasPrefix(rel, "..") { // the runner's path with its links resolved
			rel, err = filepath.Rel(realProject, filepath.FromSlash(f.Name))
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
		}
		rel = filepath.ToSlash(rel)
		f.Name = filepath.Join(project, filepath.FromSlash(rel))
		if top, kids, err := jsTests(project, rel); err == nil {
			for _, it := range top {
				known[it.ID] = true
			}
			for _, ks := range kids {
				for _, it := range ks {
					known[it.ID] = true
				}
			}
		}
		if len(f.AssertionResults) == 0 && f.Status == "failed" { // the file did not load
			rep.Add(rhunext.TestResult{Item: "js:" + rel, State: rhunext.TestErrored, Duration: rhunext.NoDuration,
				Messages: []rhunext.TestMessage{{Text: string(stripANSI([]byte(f.Message)))}}})
			continue
		}
		for _, t := range f.AssertionResults {
			id := "js:" + rel + "::" + strings.Join(append(append([]string(nil), t.Ancestors...), t.Title), " > ")
			res := rhunext.TestResult{Item: id, State: rhunext.TestPassed, Duration: rhunext.NoDuration}
			if t.Duration != nil {
				res.Duration = time.Duration(*t.Duration * float64(time.Millisecond))
			}
			switch t.Status {
			case "failed":
				res.State = rhunext.TestFailed
				text := string(stripANSI([]byte(strings.Join(t.Failures, "\n\n"))))
				m := rhunext.TestMessage{Text: text}
				if e := reJSExpected.FindStringSubmatch(text); e != nil {
					if g := reJSReceived.FindStringSubmatch(text); g != nil {
						exp, act := strings.TrimSpace(e[1]), strings.TrimSpace(g[1])
						m.Expected, m.Actual = &exp, &act
					}
				} else if c := reChai.FindStringSubmatch(text); c != nil { // Vitest: expected 4 to be 5
					act, exp := strings.TrimSpace(c[1]), strings.TrimSpace(c[2])
					m.Expected, m.Actual = &exp, &act
				}
				for _, at := range reJSAt.FindAllStringSubmatch(text, -1) {
					if strings.HasSuffix(filepath.ToSlash(at[1]), rel) {
						var line, col int
						fmt.Sscanf(at[2], "%d", &line)
						fmt.Sscanf(at[3], "%d", &col)
						m.Path = wire(f.Name)
						m.Range = &rhunext.Range{Start: rhunext.Pos{Line: line, Col: col}, End: rhunext.Pos{Line: line, Col: col}}
						break
					}
				}
				res.Messages = []rhunext.TestMessage{m}
			case "pending", "skipped", "todo", "disabled":
				if j.pattern != "" && !j.selected(id) {
					continue // left out by -t, not skipped: it keeps its last result
				}
				res.State = rhunext.TestSkipped
			}
			// a test with a computed name, or an each-case: an item of its own under the file
			if !known[id] {
				known[id] = true
				rep.AddItems("js:"+rel, rhunext.TestItem{ID: id, Label: strings.TrimPrefix(id, "js:"+rel+"::"),
					Kind: rhunext.TestCase, Path: wire(f.Name), Range: jsLocation(t.Location)})
			}
			rep.Add(res)
		}
	}
}

func jsLocation(l *struct{ Line, Column int }) *rhunext.Range {
	if l == nil || l.Line == 0 {
		return nil
	}
	return &rhunext.Range{Start: rhunext.Pos{Line: l.Line, Col: l.Column + 1}, End: rhunext.Pos{Line: l.Line, Col: l.Column + 1}}
}

// ---- debug: the Debug extension's js-debug on the runner, in band

func (a *jsAdapter) debug(x *ext, r rhunext.TestRun, ids []string, rep *rhunext.TestReporter) error {
	jobs := a.jobs(ids)
	if len(jobs) == 0 {
		return errNothing
	}
	j := jobs[0]
	a.publish(j, rep)
	if j.pkg.bin == "" {
		return fmt.Errorf("%s is not installed in %s: run npm install", j.pkg.runner, j.pkg.dir)
	}
	report := stateFile(fmt.Sprintf("js-debug%d.json", r.Run))
	os.Remove(report)
	defer os.Remove(report)
	args := j.command(wire(report), true)
	var cfg rhunext.DebugConfig
	cfg.Set("type", rhunext.DebugStr("node"))
	cfg.Set("request", rhunext.DebugStr("launch"))
	cfg.Set("program", rhunext.DebugStr(wire(args[0])))
	cfg.SetList("args", args[1:])
	cfg.Set("cwd", rhunext.DebugStr(wire(j.pkg.dir)))
	cfg.Set("console", rhunext.DebugStr("internalConsole"))
	if len(jobs) > 1 {
		rep.Add(rhunext.TestResult{Duration: rhunext.NoDuration,
			Output: []byte("Debugging takes one package at a time: the first selected is debugged\n")})
	}
	started(rep, j.ids)
	rep.Flush()
	d, ok, err := x.debugSession(r, debugName(j.ids), cfg)
	if err != nil {
		return fmt.Errorf("debug: %v", err)
	}
	// js-debug says nothing of the exit code: the results are the runner's report, when it wrote one
	if b, err := os.ReadFile(report); ok && err == nil {
		a.report(j, b, rep)
		return nil
	}
	for _, res := range debugResults(j.ids, d, ok) {
		rep.Add(res)
	}
	return nil
}
