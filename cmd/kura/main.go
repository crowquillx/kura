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
	"strings"
	"syscall"

	"github.com/crowquillx/kura/internal/api"
	"github.com/crowquillx/kura/internal/app"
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
                                     (--reference-name NAME --reference-path PATH defines a reference library
                                     another tool owns, lists it, and reports what it already holds)
  ownership list [--entries]         library anime that a reference library already holds
  ownership check --aid N            is this anime, or its franchise, in a reference library
  ownership scan [--root NAME]       list the reference roots again
  identify --rerun                   identify every asset again
  review list                        list identifications waiting for a person
  review confirm --asset N --episode AID:LABEL[,AID:LABEL...]
  publish --presentation NAME        plan and apply the published tree (--mode franchise|anidb when it is created)
  presentation list                  list presentations and their modes
  presentation shows --presentation NAME
                                     the stored shows and seasons of a franchise presentation
  presentation convert --presentation NAME --mode franchise|anidb [--dry-run]
                                     re-plan in another mode; links are moved, not removed
  presentation renumber --presentation NAME --show ID
                                     number the seasons of one show in the order of first airing
  presentation rename --presentation NAME --show ID [--title T] [--year N]
                                     name a show and its seasons from the metadata again, or as given
  presentation place --presentation NAME --aid N [--show ID | --own-show] [--season N] [--title T]
                                     move an anime to another show, make it its own show, set its season or title
  presentation show-id --presentation NAME [--show ID] --mode none|synthetic_imdb|tmdb|inherit
                                     which provider ID the tvshow.nfo files carry: for the presentation, or for one show
  metadata refresh [--aid N] [--force] [--ties] [--thumbs N]
                                     fetch metadata from AniList and ani.zip for library anime that are due;
                                     --ties: for the candidates of open reviews, then identify the files that tie between anime again
  metadata status                    what is stored, what is due, images waiting
  settings list | get KEY | set KEY VALUE | unset KEY
                                     the typed settings the API validates, and the media server, AniDB and
                                     SeaDex configurations; secrets are write-only (set KEY --value-file -)
  apikey create --name NAME [--scope SCOPE ...]
                                     create an API key owned by no user and print it once, on standard output
  apikey list | revoke --id N        list every API key; end one, at once, also for a running server
  acquisition list [--state S]       every acquisition with its state
  acquisition remove --id N [--blocklist] [--reason TEXT]
                                     end an acquisition in any state: its imported files leave the library,
                                     an unfinished job is cancelled, and the backend is asked through its API
                                     to delete content nothing else uses; --blocklist bars the release
  backup --out FILE [--with-images] [--with-key]
                                     archive the database (online), the dataset files and optionally the
                                     image cache and the secret key
  restore --from FILE [--force]      put a backup into the data directory (which must be empty without --force)
  library rebuild --presentation NAME
                                     re-create the published tree from the database on an empty root
  arr add --name NAME --url URL --api-key-file PATH [--profile NAME|ID]
                                     register a Sonarr instance whose quality profile and custom formats a
                                     Kura profile can take its scoring from; also list, test, remove, status, sync, import
  profile sync-arr --profile NAME|ID [--source NAME] [--arr-profile NAME|ID] [--dry-run]
                                     replace the Sonarr section of a Kura profile with the instance's current one
  profile from-arr --source NAME [--arr-profile NAME|ID] [--name NAME]
                                     create a Kura profile from a Sonarr profile; also list, unlink-arr, explain
  secrets status | reset --yes       encryption of stored secrets; reset removes what cannot be read
  report                             counts and I/O counters
  anidb status                       limiters, budgets, back-off, cache and queues of the AniDB integration
  anidb test                         one UDP PING, one UDP AUTH and one HTTP request, through the limiters
  anidb fetch --aid N [--force]      fetch and store the metadata of one anime, within the AniDB rules
  serve                              run the HTTP server, the job worker and the scheduler
  healthcheck                        exit 0 when a running server answers /api/v1/health
  version                            print the version, the commit and the build date (also --version)

Global flags:
`

// metadataServices returns the services AniList, ani.zip and the image
// hosts are reached at. The tests of this package replace it, so that no
// test reaches the network; KURA_OFFLINE=1 does the same for a test that
// runs the built binary (the Playwright suite).
var metadataServices = func() app.MetadataServices {
	if offline() {
		return app.MetadataServices{}
	}
	return app.DefaultMetadataServices()
}

// offline reports whether KURA_OFFLINE asks for no metadata services.
func offline() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KURA_OFFLINE"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// env is the state shared by every command. The wiring itself lives in
// internal/app, which the HTTP server shares.
type env struct {
	ctx     context.Context
	out     io.Writer
	errOut  io.Writer
	log     *slog.Logger
	dataDir string
	// manifest and sizes switch on manifest mode: the filesystem is an
	// in-memory tree built from two TSV files instead of the real one.
	manifest, sizes string
	store           *store.Store
	app             *app.App
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// healthcheck talks to a running server; it must not open the database.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(os.Args[2:], os.Stderr))
	}
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run executes one command line and returns the exit code.
func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	a := &env{ctx: ctx, out: out, errOut: errOut}
	gf := flag.NewFlagSet("kura", flag.ContinueOnError)
	gf.SetOutput(errOut)
	gf.Usage = func() { fmt.Fprint(errOut, usage); gf.PrintDefaults() }
	gf.StringVar(&a.dataDir, "data-dir", envOr("KURA_DATA_DIR", "./data"), "directory for the database and dataset files (env KURA_DATA_DIR)")
	logFormat := gf.String("log-format", "text", "log format: text or json")
	gf.StringVar(&a.manifest, "manifest", "", "manifest mode: TSV of `link path<TAB>link target`, link paths relative to the library root")
	gf.StringVar(&a.sizes, "sizes", "", "manifest mode: TSV of `size<TAB>target path`")
	showVersion := gf.Bool("version", false, "print the version, the commit and the build date, and exit")
	if err := gf.Parse(args); err != nil {
		return 2
	}
	// The version needs no data directory and must not open the database.
	if *showVersion || gf.Arg(0) == "version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	switch *logFormat {
	case "text":
		a.log = slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{ReplaceAttr: api.RedactAttr}))
	case "json":
		a.log = slog.New(slog.NewJSONHandler(errOut, &slog.HandlerOptions{ReplaceAttr: api.RedactAttr}))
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
		"datasets":     a.cmdDatasets,
		"import":       a.cmdImport,
		"identify":     a.cmdIdentify,
		"review":       a.cmdReview,
		"publish":      a.cmdPublish,
		"report":       a.cmdReport,
		"anidb":        a.cmdAniDB,
		"presentation": a.cmdPresentation,
		"metadata":     a.cmdMetadata,
		"ownership":    a.cmdOwnership,
		"settings":     a.cmdSettings,
		"backup":       a.cmdBackup,
		"apikey":       a.cmdAPIKey,
		"acquisition":  a.cmdAcquisition,
		"library":      a.cmdLibrary,
		"secrets":      a.cmdSecrets,
		"arr":          a.cmdArr,
		"profile":      a.cmdProfile,
		"serve":        a.cmdServe,
	}
	// restore replaces the database: it runs before anything opens it.
	if rest[0] == "restore" {
		return restore(ctx, a.dataDir, rest[1:], out, errOut)
	}
	cmd, ok := cmds[rest[0]]
	if !ok {
		fmt.Fprintf(errOut, "kura: unknown command %q\n", rest[0])
		gf.Usage()
		return 2
	}
	app.Version = version
	rt, err := app.Open(ctx, app.Options{DataDir: a.dataDir, Log: a.log, FS: a.filesystem, Metadata: metadataServices(), SecretKeyFile: os.Getenv("KURA_SECRET_KEY_FILE")})
	if err != nil {
		fmt.Fprintf(errOut, "kura: %v\n", err)
		return 1
	}
	defer rt.Close()
	a.app, a.store = rt, rt.Store
	if err := cmd(rest[1:]); err != nil {
		if err == flag.ErrHelp {
			return 2
		}
		a.log.Error(rest[0]+" failed", "error", err)
		return 1
	}
	return 0
}

func (a *env) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("kura "+name, flag.ContinueOnError)
	fs.SetOutput(a.errOut)
	return fs
}

func (a *env) datasets() *datasets.Manager { return a.app.Datasets() }

// engine loads the active datasets and builds the import engine over the
// real filesystem or, in manifest mode, the in-memory one.
func (a *env) engine() (*importer.Engine, error) { return a.app.Engine(a.ctx) }

// filesystem returns the metadata-only filesystem every command uses to look
// at library roots and mounts.
func (a *env) filesystem() (fsmeta.FS, error) {
	if a.manifest == "" {
		if a.sizes != "" {
			return nil, fmt.Errorf("--sizes needs --manifest")
		}
		return fsmeta.NewOSFS(fsmeta.OSOptions{}), nil
	}
	return a.manifestFS()
}
