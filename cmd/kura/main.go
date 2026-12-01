// Command kura is Kura's command-line interface for the import slice:
// datasets, import, identification, review, publishing and reporting.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
)

const usage = `kura: anime library manager for remotely mounted media

Usage: kura [global flags] <command> [flags]

Commands:
  datasets update [SOURCE...]        download mapping datasets (anime-lists, animap)
  datasets import-file SOURCE PATH   import a dataset from a local file
  datasets status                    list dataset imports
  import --root NAME                 walk a library root, identify every file
  identify --rerun                   identify every asset again
  review list                        list identifications waiting for a person
  review confirm --asset N --episode AID:LABEL[,AID:LABEL...]
  publish --presentation NAME        plan and apply the published tree
  report                             counts and I/O counters

Global flags:
`

// app is the state shared by every command.
type app struct {
	ctx     context.Context
	out     io.Writer
	errOut  io.Writer
	log     *slog.Logger
	dataDir string
	// manifest and sizes switch on manifest mode: the filesystem is an
	// in-memory tree built from two TSV files instead of the real one.
	manifest, sizes string
	store           *store.Store
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run executes one command line and returns the exit code.
func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	a := &app{ctx: ctx, out: out, errOut: errOut}
	gf := flag.NewFlagSet("kura", flag.ContinueOnError)
	gf.SetOutput(errOut)
	gf.Usage = func() { fmt.Fprint(errOut, usage); gf.PrintDefaults() }
	gf.StringVar(&a.dataDir, "data-dir", "./data", "directory for the database and dataset files")
	logFormat := gf.String("log-format", "text", "log format: text or json")
	gf.StringVar(&a.manifest, "manifest", "", "manifest mode: TSV of `link path<TAB>link target`, link paths relative to the library root")
	gf.StringVar(&a.sizes, "sizes", "", "manifest mode: TSV of `size<TAB>target path`")
	if err := gf.Parse(args); err != nil {
		return 2
	}
	switch *logFormat {
	case "text":
		a.log = slog.New(slog.NewTextHandler(errOut, nil))
	case "json":
		a.log = slog.New(slog.NewJSONHandler(errOut, nil))
	default:
		fmt.Fprintf(errOut, "kura: unknown --log-format %q\n", *logFormat)
		return 2
	}
	rest := gf.Args()
	if len(rest) == 0 {
		gf.Usage()
		return 2
	}
	cmds := map[string]func(args []string) error{
		"datasets": a.cmdDatasets,
		"import":   a.cmdImport,
		"identify": a.cmdIdentify,
		"review":   a.cmdReview,
		"publish":  a.cmdPublish,
		"report":   a.cmdReport,
	}
	cmd, ok := cmds[rest[0]]
	if !ok {
		fmt.Fprintf(errOut, "kura: unknown command %q\n", rest[0])
		gf.Usage()
		return 2
	}
	if err := os.MkdirAll(a.dataDir, 0o755); err != nil {
		fmt.Fprintf(errOut, "kura: %v\n", err)
		return 1
	}
	st, err := store.Open(ctx, filepath.Join(a.dataDir, "kura.db"))
	if err != nil {
		fmt.Fprintf(errOut, "kura: %v\n", err)
		return 1
	}
	defer st.Close()
	a.store = st
	if err := cmd(rest[1:]); err != nil {
		if err == flag.ErrHelp {
			return 2
		}
		a.log.Error(rest[0]+" failed", "error", err)
		return 1
	}
	return 0
}

func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("kura "+name, flag.ContinueOnError)
	fs.SetOutput(a.errOut)
	return fs
}

func (a *app) datasets() *datasets.Manager {
	return &datasets.Manager{Store: a.store, Dir: filepath.Join(a.dataDir, "datasets")}
}

// engine loads the active datasets and builds the import engine over the
// real filesystem or, in manifest mode, the in-memory one.
func (a *app) engine() (*importer.Engine, error) {
	data, err := a.datasets().Load(a.ctx)
	if err != nil {
		return nil, err
	}
	fsys, err := a.filesystem()
	if err != nil {
		return nil, err
	}
	e := importer.New(fsys, a.store, data)
	e.Log = a.log
	return e, nil
}

// filesystem returns the metadata-only filesystem every command uses to look
// at library roots and mounts.
func (a *app) filesystem() (fsmeta.FS, error) {
	if a.manifest == "" {
		if a.sizes != "" {
			return nil, fmt.Errorf("--sizes needs --manifest")
		}
		return fsmeta.NewOSFS(fsmeta.OSOptions{}), nil
	}
	return a.manifestFS()
}
