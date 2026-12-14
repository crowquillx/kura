package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

func (a *env) printJSON(v any) error {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (a *env) table() *tabwriter.Writer { return tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0) }

func (a *env) cmdDatasets(args []string) error {
	if len(args) == 0 {
		return errors.New("datasets needs a subcommand: update, import-file or status")
	}
	m := a.datasets()
	fs := a.flags("datasets " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	var results []datasets.Result
	var failed []error
	switch args[0] {
	case "update":
		names := fs.Args()
		if len(names) == 0 {
			for _, s := range datasets.Sources {
				names = append(names, s.Name)
			}
		}
		// Every source is tried; one that fails keeps its last good import
		// and is reported after the others.
		for _, n := range names {
			r, err := m.Update(a.ctx, n)
			if err != nil {
				if errors.Is(err, datasets.ErrUnknownSource) || a.ctx.Err() != nil {
					return err
				}
				failed = append(failed, err)
				continue
			}
			results = append(results, r)
		}
	case "import-file":
		if fs.NArg() != 2 {
			return errors.New("usage: kura datasets import-file SOURCE PATH")
		}
		r, err := m.ImportFile(a.ctx, fs.Arg(0), fs.Arg(1))
		if err != nil {
			return err
		}
		results = append(results, r)
	case "status":
		rows, err := m.Status(a.ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(rows)
		}
		w := a.table()
		fmt.Fprintln(w, "ID\tSOURCE\tSTATUS\tSIZE\tSHA256\tFETCHED\tROWS\tREASON")
		for _, r := range rows {
			fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", r.ID, r.Source, r.Status, r.Size, r.Sha256[:12], r.FetchedAt, r.RowCounts, r.RejectReason)
		}
		return w.Flush()
	default:
		return fmt.Errorf("unknown datasets subcommand %q", args[0])
	}
	if *asJSON {
		if err := a.printJSON(results); err != nil {
			return err
		}
		return errors.Join(failed...)
	}
	rejected := false
	for _, r := range results {
		fmt.Fprintf(a.out, "%s: %s", r.Source, r.Outcome)
		if r.SHA256 != "" {
			fmt.Fprintf(a.out, " sha256=%s size=%d", r.SHA256[:12], r.Size)
		}
		if len(r.Counts) > 0 {
			b, _ := json.Marshal(r.Counts)
			fmt.Fprintf(a.out, " rows=%s", b)
		}
		if r.Reason != "" {
			fmt.Fprintf(a.out, " reason=%q", r.Reason)
		}
		fmt.Fprintln(a.out)
		rejected = rejected || r.Outcome == datasets.OutcomeRejected
	}
	if rejected {
		failed = append(failed, errors.New("a dataset was rejected; the previous import stays active"))
	}
	return errors.Join(failed...)
}

type mapFlag []fsmeta.Mapping

func (m *mapFlag) String() string { return fmt.Sprint(*m) }
func (m *mapFlag) Set(v string) error {
	from, to, ok := strings.Cut(v, "=")
	if !ok {
		return errors.New("want from=to")
	}
	*m = append(*m, fsmeta.Mapping{From: from, To: to})
	return nil
}

// upsertRoot creates a storage root or updates its paths.
func (a *env) upsertRoot(name, kind, path, mediaPath, sentinel string, sameDevice bool) error {
	return a.app.UpsertRoot(a.ctx, name, kind, path, mediaPath, sentinel, sameDevice)
}

func (a *env) cmdImport(args []string) error {
	fs := a.flags("import")
	root := fs.String("root", "", "name of the library storage root to import (required)")
	libPath := fs.String("library-path", "", "define or update the library root: its path as Kura sees it")
	libMedia := fs.String("library-media-path", "", "the library root as the media server sees it (default: the same path)")
	mountName := fs.String("mount-name", "mount", "name of the mount storage root that --mount-path defines")
	mountPath := fs.String("mount-path", "", "define or update a mount root: its path as Kura sees it")
	mountMedia := fs.String("mount-media-path", "", "the mount as the media server sees it (default: the same path)")
	sentinel := fs.String("mount-sentinel", "", "path inside the mount that must exist while it is up, e.g. __all__; also left out of release names")
	notMountpoint := fs.Bool("mount-not-mountpoint", false, "the mount path is a plain directory; skip the device-ID test")
	refName := fs.String("reference-name", "reference", "name of the reference storage root that --reference-path defines")
	refPath := fs.String("reference-path", "", "define or update a reference root: a library another tool owns, which Kura only lists to learn which AniDB anime it holds")
	var maps mapFlag
	fs.Var(&maps, "map", "translate link targets: `from=to`, repeatable (the namespace links were written in to Kura's)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *root == "" && *refPath == "" {
		return errors.New("import needs --root NAME")
	}
	if *refPath != "" {
		// A reference root is listed, never imported: no link in it is
		// read and nothing in it is statted or written.
		if err := a.upsertRoot(*refName, importer.RootReference, *refPath, "", "", false); err != nil {
			return err
		}
		res, err := a.scanReference(*refName, *asJSON)
		if err != nil {
			return err
		}
		if *root == "" {
			if *asJSON {
				return a.printJSON(res)
			}
			return nil
		}
	}
	if *libPath != "" {
		if err := a.upsertRoot(*root, "library", *libPath, *libMedia, "", false); err != nil {
			return err
		}
	}
	if *mountPath != "" {
		if err := a.upsertRoot(*mountName, "mount", *mountPath, *mountMedia, *sentinel, *notMountpoint); err != nil {
			return err
		}
	}
	if len(maps) > 0 {
		if _, err := fsmeta.NewPathMap(maps...); err != nil {
			return err
		}
		if err := a.store.SetSetting(a.ctx, importer.SettingPathMap, []fsmeta.Mapping(maps)); err != nil {
			return err
		}
	}
	e, err := a.engine()
	if err != nil {
		return err
	}
	// The command line and the server share one job kind and one dedupe key
	// per root, so an import here and a scan there cannot overlap.
	jobID, created, err := e.Enqueue(a.ctx, *root)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("a scan of %q is already queued or running as job %d (by a running server or another import); nothing was done", *root, jobID)
	}
	host, _ := os.Hostname()
	rep, err := e.RunJob(a.ctx, fmt.Sprintf("cli:%s:%d", host, os.Getpid()), jobID)
	if errors.Is(err, importer.ErrJobTaken) {
		return fmt.Errorf("job %d for %q was taken by a running server's worker; its result is on the job (kura serve: GET /api/v1/jobs/%d)", jobID, *root, jobID)
	}
	if err != nil {
		return err
	}
	// Whatever the external manager placed was imported; whether a
	// reference library already holds it is raised now.
	owned, err := a.app.RefreshOwnership(a.ctx)
	if err != nil {
		return err
	}
	reports := []importer.Report{rep}
	if *asJSON {
		return a.printJSON(reports)
	}
	defer a.printOwnership(owned)
	for _, r := range reports {
		fmt.Fprintf(a.out, "import %s: %d links, %d local files, %d assets (%d new, %d changed), sources %d new / %d changed / %d gone\n",
			r.Root, r.Links, r.LocalFiles, r.Assets, r.AssetsNew, r.AssetsChanged, r.SourcesNew, r.SourcesChanged, r.SourcesGone)
		fmt.Fprintf(a.out, "  observed states: %v; mounts: %v\n", r.ByState, r.Mounts)
		fmt.Fprintf(a.out, "  assets without a library link: %d checked, %d gone\n", r.Unreferenced, r.UnreferencedMissing)
		fmt.Fprintf(a.out, "  identifications: %d considered, %d created %v, %d unchanged, %d superseded, %d manual kept\n",
			r.Identify.Considered, r.Identify.Created, r.Identify.ByStatus, r.Identify.Unchanged, r.Identify.Superseded, r.Identify.ManualKept)
		fmt.Fprintf(a.out, "  skipped entries %d, unmapped targets %d, targets not files %d, walk errors %d\n",
			r.SkippedEntries, r.UnmappedTarget, r.TargetNotFile, len(r.WalkErrors))
		for name, s := range r.IO {
			fmt.Fprintf(a.out, "  io %s: readdir=%d lstat=%d stat=%d readlink=%d content_opens=%d content_bytes_read=%d\n",
				name, s.ReadDir.Calls, s.Lstat.Calls, s.Stat.Calls, s.Readlink.Calls, s.ContentOpens, s.ContentBytesRead)
		}
		fmt.Fprintf(a.out, "  events written %d, changed=%v, took %s\n", r.Events, r.Changed(), r.Duration.Round(1e6))
	}
	return nil
}

func (a *env) cmdIdentify(args []string) error {
	fs := a.flags("identify")
	rerun := fs.Bool("rerun", false, "identify every asset again; manual decisions are kept")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*rerun {
		return errors.New("identify needs --rerun (new assets are identified by import)")
	}
	e, err := a.engine()
	if err != nil {
		return err
	}
	st, err := e.Reidentify(a.ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.printJSON(st)
	}
	fmt.Fprintf(a.out, "identify: %d considered, %d unchanged, %d created %v, %d superseded, %d manual kept\n",
		st.Considered, st.Unchanged, st.Created, st.ByStatus, st.Superseded, st.ManualKept)
	return nil
}

// parseRefs reads "239:103,239:S2" into episode references.
func parseRefs(s string) ([]domain.EpisodeRef, error) {
	var out []domain.EpisodeRef
	for _, part := range strings.Split(s, ",") {
		aidText, label, ok := strings.Cut(strings.TrimSpace(part), ":")
		aid, err := strconv.Atoi(aidText)
		if !ok || err != nil || aid <= 0 || label == "" {
			return nil, fmt.Errorf("episode %q: want AID:LABEL, e.g. 239:103 or 239:S2", part)
		}
		ref := domain.EpisodeRef{AID: aid, Kind: domain.KindRegular}
		if k := domain.EpKind(strings.ToUpper(label[:1])); domain.ValidKind(k) && k != domain.KindRegular {
			ref.Kind, label = k, label[1:]
		}
		if ref.Number, err = strconv.Atoi(label); err != nil || ref.Number <= 0 {
			return nil, fmt.Errorf("episode %q: bad number", part)
		}
		out = append(out, ref)
	}
	return out, nil
}

func (a *env) cmdReview(args []string) error {
	if len(args) == 0 {
		return errors.New("review needs a subcommand: list or confirm")
	}
	fs := a.flags("review " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	asset := fs.Int64("asset", 0, "asset ID (confirm)")
	episode := fs.String("episode", "", "episodes to confirm: AID:LABEL[,AID:LABEL...] (confirm)")
	note := fs.String("note", "", "free text stored with the decision (confirm)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "list":
		rows, err := a.store.Q().ListReview(a.ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return a.printJSON(rows)
		}
		reason := ""
		for _, r := range rows {
			if r.Reason != reason {
				reason = r.Reason
				fmt.Fprintf(a.out, "\n== %s\n", reason)
			}
			fmt.Fprintf(a.out, "asset %d  %s:%s  [%s]\n    %s\n", r.AssetID, r.RootName, r.RelPath, r.State, r.Summary)
		}
		fmt.Fprintf(a.out, "\n%d identifications need review\n", len(rows))
		return nil
	case "confirm":
		if *asset == 0 || *episode == "" {
			return errors.New("usage: kura review confirm --asset N --episode AID:LABEL[,...]")
		}
		refs, err := parseRefs(*episode)
		if err != nil {
			return err
		}
		e, err := a.engine()
		if err != nil {
			return err
		}
		if err := e.Confirm(a.ctx, *asset, refs, *note); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "asset %d confirmed\n", *asset)
		return nil
	}
	return fmt.Errorf("unknown review subcommand %q", args[0])
}

// reportData is the JSON form of `kura report`.
type reportData struct {
	Anime         int64            `json:"anime"`
	Episodes      int64            `json:"episodes"`
	Sources       int64            `json:"source_links"`
	AssetsByState map[string]int64 `json:"assets_by_state"`
	// Unreferenced counts the available assets no library link points at
	// any more: files the external manager stopped using.
	Unreferenced    int64         `json:"assets_unreferenced"`
	Identifications []identCount  `json:"identifications"`
	ReviewReasons   []reasonCount `json:"review_reasons"`
	// SourceFindings counts the open findings about library links, by kind
	// ("wrong_link": a link that points at a file under the wrong episode).
	SourceFindings map[string]int64      `json:"source_findings"`
	IO             []db.SumIOCountersRow `json:"io"`
	IOTotal        ioTotal               `json:"io_total"`
	Datasets       []db.DatasetImport    `json:"active_datasets"`
	Events         int64                 `json:"events"`
	// ReferenceEntries counts the (anime, folder) pairs seen in reference
	// libraries; OwnershipConflicts the library anime one of them holds.
	ReferenceEntries   int    `json:"reference_entries"`
	OwnershipConflicts int64  `json:"ownership_conflicts"`
	StateHash          string `json:"state_hash,omitempty"`
}

type identCount struct {
	Status string `json:"status"`
	Tier   string `json:"tier"`
	N      int64  `json:"n"`
}

type reasonCount struct {
	Reason string `json:"reason"`
	N      int64  `json:"n"`
}

type ioTotal struct {
	MetadataCalls    int64 `json:"metadata_calls"`
	ContentOpens     int64 `json:"content_opens"`
	ContentBytesRead int64 `json:"content_bytes_read"`
}

func (a *env) cmdReport(args []string) error {
	fs := a.flags("report")
	asJSON := fs.Bool("json", false, "print JSON")
	stateHash := fs.Bool("state-hash", false, "also print a SHA-256 over every state table and the event log, to prove that a run changed nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, ctx := a.store.Q(), a.ctx
	rep := reportData{AssetsByState: map[string]int64{}, SourceFindings: map[string]int64{}}
	var err error
	if *stateHash {
		dump, err := a.store.Dump(ctx, store.StateTables...)
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(dump))
		rep.StateHash = hex.EncodeToString(sum[:])
	}
	if rep.Anime, err = q.CountAnime(ctx); err != nil {
		return err
	}
	if rep.Episodes, err = q.CountEpisodes(ctx); err != nil {
		return err
	}
	if rep.Sources, err = q.CountAssetSources(ctx); err != nil {
		return err
	}
	if rep.Events, err = q.CountEvents(ctx); err != nil {
		return err
	}
	states, err := q.CountAssetsByState(ctx)
	if err != nil {
		return err
	}
	for _, s := range states {
		rep.AssetsByState[s.State] = s.N
	}
	if rep.Unreferenced, err = q.CountUnreferencedAssets(ctx); err != nil {
		return err
	}
	idents, err := q.CountIdentificationsByStatusTier(ctx)
	if err != nil {
		return err
	}
	for _, i := range idents {
		rep.Identifications = append(rep.Identifications, identCount{i.Status, i.Tier, i.N})
	}
	reasons, err := q.CountReviewReasons(ctx)
	if err != nil {
		return err
	}
	for _, r := range reasons {
		rep.ReviewReasons = append(rep.ReviewReasons, reasonCount{r.Reason, r.N})
	}
	findings, err := q.CountOpenSourceFindings(ctx)
	if err != nil {
		return err
	}
	for _, f := range findings {
		rep.SourceFindings[f.Kind] = f.N
	}
	if rep.IO, err = q.SumIOCounters(ctx); err != nil {
		return err
	}
	for _, c := range rep.IO {
		rep.IOTotal.MetadataCalls += c.ReaddirCalls + c.LstatCalls + c.StatCalls + c.ReadlinkCalls
		rep.IOTotal.ContentOpens += c.ContentOpens
		rep.IOTotal.ContentBytesRead += c.ContentBytesRead
	}
	if rep.Datasets, err = q.ListActiveDatasetImports(ctx); err != nil {
		return err
	}
	refs, err := q.ListReferenceEntries(ctx)
	if err != nil {
		return err
	}
	rep.ReferenceEntries = len(refs)
	if rep.OwnershipConflicts, err = q.CountOwnershipConflicts(ctx); err != nil {
		return err
	}
	if *asJSON {
		return a.printJSON(rep)
	}
	w := a.table()
	fmt.Fprintf(w, "anime\t%d\nepisodes\t%d\nsource links\t%d\nevents\t%d\n", rep.Anime, rep.Episodes, rep.Sources, rep.Events)
	keys := make([]string, 0, len(rep.AssetsByState))
	for k := range rep.AssetsByState {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "assets %s\t%d\n", k, rep.AssetsByState[k])
	}
	fmt.Fprintf(w, "assets available, unreferenced\t%d\n", rep.Unreferenced)
	for _, i := range rep.Identifications {
		fmt.Fprintf(w, "identifications %s/%s\t%d\n", i.Status, i.Tier, i.N)
	}
	for _, r := range rep.ReviewReasons {
		fmt.Fprintf(w, "review reason %s\t%d\n", r.Reason, r.N)
	}
	for _, f := range findings {
		fmt.Fprintf(w, "source findings %s (open)\t%d\n", f.Kind, f.N)
	}
	fmt.Fprintf(w, "reference entries\t%d\nlibrary anime owned elsewhere\t%d\n", rep.ReferenceEntries, rep.OwnershipConflicts)
	for _, d := range rep.Datasets {
		fmt.Fprintf(w, "dataset %s\t%s (%d bytes, fetched %s)\n", d.Source, d.Sha256[:12], d.Size, d.FetchedAt)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(a.out)
	w = a.table()
	fmt.Fprintln(w, "ROOT\tSNAPSHOTS\tREADDIR\tLSTAT\tSTAT\tREADLINK\tERRORS\tNOT_EXIST\tTIMEOUTS\tCONTENT_OPENS\tCONTENT_BYTES_READ")
	for _, c := range rep.IO {
		fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", c.RootName, c.Snapshots, c.ReaddirCalls, c.LstatCalls, c.StatCalls,
			c.ReadlinkCalls, c.Errors, c.NotExist, c.Timeouts, c.ContentOpens, c.ContentBytesRead)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "\nio total: metadata_calls=%d content_opens=%d content_bytes_read=%d\n",
		rep.IOTotal.MetadataCalls, rep.IOTotal.ContentOpens, rep.IOTotal.ContentBytesRead)
	if rep.StateHash != "" {
		fmt.Fprintf(a.out, "state hash: %s\n", rep.StateHash)
	}
	return nil
}
