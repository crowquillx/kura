package fsmeta

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// AllowDirective marks one source line as an approved exception to the
// content-I/O ban. It must sit on the same line as the call it excuses and
// must carry a reason:
//
//	f, err := root.OpenFile(tmp, flags, 0o644) //kura:allow-content-io writes Kura's own sidecar
//
// A directive with no reason, or one that excuses nothing, is itself a
// finding, so stale exceptions do not pile up.
const AllowDirective = "//kura:allow-content-io"

// bannedCalls lists, per import path, the functions that open, read or
// execute something. Each needs an AllowDirective to be used.
var bannedCalls = map[string]map[string]bool{
	"os": set("Open", "OpenFile", "ReadFile", "Create", "CreateTemp",
		"OpenRoot", "OpenInRoot", "DirFS", "CopyFS", "NewFile"),
	"io":                    set("ReadAll"),
	"io/ioutil":             set("ReadFile", "ReadAll", "TempFile"),
	"io/fs":                 set("ReadFile"),
	"syscall":               set("Open", "Openat", "Read", "Pread"),
	"golang.org/x/sys/unix": set("Open", "Openat", "Openat2", "Read", "Pread"),
	"os/exec":               set("Command", "CommandContext"), // no ffprobe
}

// bannedMethods are method names that open files on handles such as *os.Root
// or an fs.FS. A purely syntactic check cannot know the receiver type, so any
// receiver that is not an imported package is flagged. This is strict on
// purpose; annotate the false positives.
var bannedMethods = set("Open", "OpenFile", "ReadFile", "Create", "OpenRoot")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Finding is one violation found by CheckNoContentReads.
type Finding struct {
	Pos  token.Position
	What string
}

func (f Finding) String() string { return fmt.Sprintf("%s: %s", f.Pos, f.What) }

// CheckNoContentReads parses the non-test Go files directly inside each
// directory and reports every reference to a banned function or method that
// has no AllowDirective. A directory with no Go files is an error, so a
// mistyped path cannot pass silently.
//
// The check is syntactic. It catches the standard ways to read a file or run
// a program; it does not follow calls into other packages and is not a proof.
func CheckNoContentReads(dirs ...string) ([]Finding, error) {
	var out []Finding
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			n++
			fs, err := checkFile(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			out = append(out, fs...)
		}
		if n == 0 {
			return nil, fmt.Errorf("fsmeta: no Go source files in %s", dir)
		}
	}
	return out, nil
}

func checkFile(path string) ([]Finding, error) {
	fset := token.NewFileSet()
	// A nil src makes the parser load the file itself.
	file, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []Finding
	report := func(pos token.Pos, format string, args ...any) {
		out = append(out, Finding{Pos: fset.Position(pos), What: fmt.Sprintf(format, args...)})
	}

	type allow struct {
		pos  token.Pos
		used bool
	}
	allows := map[int]*allow{}
	for _, group := range file.Comments {
		for _, c := range group.List {
			if !strings.HasPrefix(c.Text, AllowDirective) {
				continue
			}
			rest := c.Text[len(AllowDirective):]
			if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				continue // some other directive that shares the prefix
			}
			if strings.TrimSpace(rest) == "" {
				report(c.Pos(), "%s needs a reason", AllowDirective)
				continue
			}
			allows[fset.Position(c.Pos()).Line] = &allow{pos: c.Pos()}
		}
	}

	imports := map[string]string{} // local name -> import path
	for _, imp := range file.Imports {
		ipath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		name := ipath[strings.LastIndex(ipath, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." && bannedCalls[ipath] != nil {
			report(imp.Pos(), "dot import of %q hides banned calls", ipath)
			continue
		}
		imports[name] = ipath
	}

	flag := func(pos token.Pos, what string) {
		if a := allows[fset.Position(pos).Line]; a != nil {
			a.used = true
			return
		}
		report(pos, "%s is forbidden here; Kura must not open or read file content (annotate a deliberate exception with %s <reason>)", what, AllowDirective)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if ipath, ok := imports[id.Name]; ok {
				if bannedCalls[ipath][sel.Sel.Name] {
					flag(sel.Pos(), ipath+"."+sel.Sel.Name)
				}
				return true
			}
		}
		if bannedMethods[sel.Sel.Name] {
			flag(sel.Sel.Pos(), "method ."+sel.Sel.Name)
		}
		return true
	})

	for _, a := range allows {
		if !a.used {
			report(a.pos, "%s excuses nothing on this line", AllowDirective)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos.Offset < out[j].Pos.Offset })
	return out, nil
}

// TB is the part of testing.TB that AssertNoContentReads needs. Taking an
// interface keeps the testing package out of non-test builds.
type TB interface {
	Helper()
	Errorf(format string, args ...any)
}

// AssertNoContentReads fails t for every finding in the given package
// directories. Every Kura package that touches the filesystem should call it
// from a test with its own directory.
func AssertNoContentReads(t TB, dirs ...string) {
	t.Helper()
	findings, err := CheckNoContentReads(dirs...)
	if err != nil {
		t.Errorf("content-read check could not run: %v", err)
		return
	}
	for _, f := range findings {
		t.Errorf("%s", f)
	}
}
