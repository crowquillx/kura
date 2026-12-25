// Package publish materialises Kura's virtual library: a tree of leaf
// symlinks into remote mounts, plus small regular sidecar files, under a
// library root that Kura owns.
//
// The publisher changes only what the caller's Owned manifest says Kura
// created, reads the tree through fsmeta (metadata only), never inspects or
// touches a link target, and confines every mutation to the library root.
// See README.md for the guarantees and the recovery model.
package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// TempPrefix starts the name of every temporary link and file the publisher
// creates. Names with this prefix are reserved inside the library root:
// Recover and CleanTemps delete them.
const TempPrefix = ".kura-tmp-"

var (
	ErrConfig          = errors.New("publish: invalid configuration")
	ErrInvalidPath     = errors.New("publish: invalid relative path")
	ErrInvalidTarget   = errors.New("publish: invalid link target")
	ErrInvalidDesired  = errors.New("publish: invalid desired state")
	ErrInvalidPlan     = errors.New("publish: invalid plan")
	ErrOutsideRoot     = errors.New("publish: path is outside the library root")
	ErrSymlinkParent   = errors.New("publish: a parent directory is not a real directory")
	ErrRootUnavailable = errors.New("publish: library root is not an available directory")
	ErrTooManyRemovals = errors.New("publish: plan removes too large a share of owned links")
	ErrPendingJournal  = errors.New("publish: journal has pending operations; run Recover first")
	ErrAborted         = errors.New("publish: apply aborted by step hook")
	ErrDrifted         = errors.New("publish: on-disk state differs from what Kura recorded")
	ErrContent         = errors.New("publish: content differs from the checksum in the plan")
)

// Link is one desired symlink.
type Link struct {
	RelPath string // path of the link, relative to the library root
	Target  string // absolute path the link points at
	Key     string // stable identity, e.g. "ep:1234"; unique among links
}

// Sidecar is one desired regular file (an .nfo, an image).
type Sidecar struct {
	RelPath string
	Content []byte
	Key     string // need not be unique; one file in a directory replaces another of the same key
	// Load, when set, supplies the content instead of Content, and Sum and
	// Size say what it must be. Apply calls it only for a file it is about to
	// write, and writes nothing when the content is not that.
	Load func() ([]byte, error)
	Sum  string // SumContent of the content
	Size int64
	// Keep marks a file whose content cannot be read now. It is never
	// written: what Kura already published at RelPath, or beside it with the
	// same Key, stays as it is. Else, if set, is wanted instead when there is
	// no such file.
	Keep bool
	Else *Sidecar
}

// Desired is the complete library tree the caller wants. Anything Kura owns
// that is absent from it will be removed.
type Desired struct {
	Links []Link
	Files []Sidecar
}

// OwnedLink is the manifest record of a symlink Kura created.
type OwnedLink struct {
	Key    string
	Target string // the target Kura last wrote
}

// OwnedFile is the manifest record of a sidecar Kura wrote.
type OwnedFile struct {
	Key  string
	Sum  string // hex SHA-256 of the content Kura last wrote
	Size int64
}

// Owned is the manifest of everything Kura created under the library root,
// keyed by relative path. The caller keeps it in its database and must update
// it in the same transaction as Journal.Commit, using Record.
type Owned struct {
	Links map[string]OwnedLink
	Files map[string]OwnedFile
	Dirs  map[string]struct{}
}

// NewOwned returns an empty manifest.
func NewOwned() Owned {
	return Owned{Links: map[string]OwnedLink{}, Files: map[string]OwnedFile{}, Dirs: map[string]struct{}{}}
}

// Clone returns a deep copy.
func (o Owned) Clone() Owned {
	c := NewOwned()
	for k, v := range o.Links {
		c.Links[k] = v
	}
	for k, v := range o.Files {
		c.Files[k] = v
	}
	for k := range o.Dirs {
		c.Dirs[k] = struct{}{}
	}
	return c
}

// Record applies the effect of one committed operation to the manifest. A
// Journal implementation calls it (or mirrors it in SQL) inside Commit.
func (o *Owned) Record(op Op) {
	if o.Links == nil {
		*o = NewOwned()
	}
	switch op.Kind {
	case OpMkdir:
		o.Dirs[op.RelPath] = struct{}{}
	case OpRmdirEmpty:
		delete(o.Dirs, op.RelPath)
	case OpCreateLink, OpRetargetLink:
		o.Links[op.RelPath] = OwnedLink{Key: op.Key, Target: op.Target}
	case OpMoveLink:
		delete(o.Links, op.OldRelPath)
		o.Links[op.RelPath] = OwnedLink{Key: op.Key, Target: op.Target}
	case OpRemoveLink:
		delete(o.Links, op.RelPath)
	case OpWriteFile:
		o.Files[op.RelPath] = OwnedFile{Key: op.Key, Sum: op.Sum, Size: op.Size}
	case OpRemoveFile:
		delete(o.Files, op.RelPath)
	}
}

// OpKind names an operation.
type OpKind string

const (
	OpMkdir        OpKind = "mkdir"
	OpCreateLink   OpKind = "create_link"
	OpRetargetLink OpKind = "retarget_link"
	OpMoveLink     OpKind = "move_link"
	OpRemoveLink   OpKind = "remove_link"
	OpWriteFile    OpKind = "write_file"
	OpRemoveFile   OpKind = "remove_file"
	OpRmdirEmpty   OpKind = "rmdir_empty"
)

// Op is one planned change. It is what the journal stores. Every field
// except Content must survive a round trip through the journal, because
// Recover decides from them whether a pending operation completed.
type Op struct {
	ID   int64  `json:"id,omitempty"` // assigned by Journal.Begin
	Kind OpKind `json:"kind"`
	Root string `json:"root"` // library root the op belongs to

	RelPath    string `json:"rel_path"`
	OldRelPath string `json:"old_rel_path,omitempty"` // move_link: where the link is now
	Key        string `json:"key,omitempty"`

	// Target is the link target after the op (create, retarget), or the
	// target the link must still have for the op to run (move, remove).
	Target string `json:"target,omitempty"`
	// OldTarget is the target a retarget expects to replace.
	OldTarget string `json:"old_target,omitempty"`

	// write_file: Size and Sum describe the new content. remove_file: Size is
	// the size the file must still have.
	Size int64  `json:"size,omitempty"`
	Sum  string `json:"sum,omitempty"`
	// Content is the sidecar body. A journal need not persist it.
	Content []byte `json:"-"`
	// Load supplies the body when Content is not set; see Sidecar.Load.
	Load func() ([]byte, error) `json:"-"`
	// Overwrite marks a write_file that replaces a file Kura owns; PrevSize
	// is the size that file must still have.
	Overwrite bool  `json:"overwrite,omitempty"`
	PrevSize  int64 `json:"prev_size,omitempty"`
	// HadPrev, PrevDev and PrevIno are filled by Apply just before Begin with
	// the identity of the file being replaced, so Recover can tell a finished
	// rename from one that never happened.
	HadPrev bool   `json:"had_prev,omitempty"`
	PrevDev uint64 `json:"prev_dev,omitempty"`
	PrevIno uint64 `json:"prev_ino,omitempty"`
}

func (op Op) String() string {
	switch op.Kind {
	case OpMoveLink:
		return fmt.Sprintf("%s %s -> %s", op.Kind, op.OldRelPath, op.RelPath)
	case OpCreateLink, OpRetargetLink, OpRemoveLink:
		return fmt.Sprintf("%s %s => %s", op.Kind, op.RelPath, op.Target)
	}
	return fmt.Sprintf("%s %s", op.Kind, op.RelPath)
}

// Config configures a Publisher.
type Config struct {
	// Root is the library root: a clean absolute path to a directory that
	// exists and that Kura owns.
	Root string
	// AllowedTargets are the clean absolute prefixes a link target must sit
	// beneath (the mount roots as the media server sees them). Root must not
	// overlap any of them.
	AllowedTargets []string
	// FS reads the library tree. Nil means an fsmeta.OSFS confined to Root,
	// which cannot inspect a target even by mistake.
	FS fsmeta.FS
	// TargetHealthy reports the health of the mount a target lives on. When
	// it is set, a link operation whose target is on a mount that is not
	// healthy is withheld: Plan lists it in Plan.Held and Apply skips it. A
	// retarget is judged by its new target alone, so a link can be moved
	// off a mount that is down; a removal waits for the mount of the target
	// it removes.
	// The publisher never judges whether a target exists; this callback is
	// its only knowledge of targets. Results are cached per allowed prefix
	// for the length of one Plan or Apply.
	TargetHealthy func(target string) fsmeta.Health
	// RepairDrift lets Plan act on owned entries whose on-disk state differs
	// from the manifest when they still look like Kura's own: a symlink whose
	// current target sits under AllowedTargets, or a regular file of another
	// size. Without it such entries are reported in Plan.Drifted and left
	// alone. Use it after a power loss or a database restore.
	RepairDrift bool
	// DirMode and FileMode default to 0o755 and 0o644.
	DirMode  fs.FileMode
	FileMode fs.FileMode
}

// Publisher plans and applies changes to one library root. It is safe for
// concurrent Plan calls; Apply and Recover must not run concurrently with
// each other or with another process writing the same root.
type Publisher struct {
	cfg  Config
	root string
	fs   fsmeta.FS
}

// New validates the configuration.
func New(cfg Config) (*Publisher, error) {
	if !cleanAbs(cfg.Root) || cfg.Root == "/" {
		return nil, fmt.Errorf("%w: root %q must be a clean absolute path other than /", ErrConfig, cfg.Root)
	}
	if len(cfg.AllowedTargets) == 0 {
		return nil, fmt.Errorf("%w: at least one allowed target prefix is required", ErrConfig)
	}
	for _, a := range cfg.AllowedTargets {
		if !cleanAbs(a) || a == "/" {
			return nil, fmt.Errorf("%w: allowed target prefix %q must be a clean absolute path other than /", ErrConfig, a)
		}
		if within(a, cfg.Root) || within(cfg.Root, a) {
			return nil, fmt.Errorf("%w: root %q and allowed target prefix %q overlap", ErrConfig, cfg.Root, a)
		}
	}
	if cfg.DirMode == 0 {
		cfg.DirMode = 0o755
	}
	if cfg.FileMode == 0 {
		cfg.FileMode = 0o644
	}
	cfg.AllowedTargets = append([]string(nil), cfg.AllowedTargets...)
	p := &Publisher{cfg: cfg, root: cfg.Root, fs: cfg.FS}
	if p.fs == nil {
		p.fs = fsmeta.NewOSFS(fsmeta.OSOptions{Root: cfg.Root})
	}
	return p, nil
}

// Root returns the library root.
func (p *Publisher) Root() string { return p.root }

func (p *Publisher) abs(rel string) string {
	if rel == "" {
		return p.root
	}
	return p.root + "/" + rel
}

func cleanAbs(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsRune(p, 0)
}

// within reports whether p equals root or lies beneath it, by whole
// components. Both must be clean absolute paths.
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+"/")
}

// ValidRelPath checks a path relative to the library root: non-empty, clean,
// not absolute, no ".." component, no NUL, and no component that uses the
// reserved TempPrefix.
func ValidRelPath(rel string) error {
	if err := relSyntax(rel); err != nil {
		return err
	}
	for _, c := range strings.Split(rel, "/") {
		if strings.HasPrefix(c, TempPrefix) {
			return fmt.Errorf("%w: %q uses the reserved prefix %s", ErrInvalidPath, rel, TempPrefix)
		}
	}
	return nil
}

// relSyntax is ValidRelPath without the TempPrefix rule, for the publisher's
// own temporary names.
func relSyntax(rel string) error {
	if rel == "" || rel == "." || filepath.IsAbs(rel) || filepath.Clean(rel) != rel || strings.ContainsRune(rel, 0) {
		return fmt.Errorf("%w: %q", ErrInvalidPath, rel)
	}
	for _, c := range strings.Split(rel, "/") {
		if c == ".." || c == "." || c == "" {
			return fmt.Errorf("%w: %q", ErrInvalidPath, rel)
		}
	}
	return nil
}

// validTarget checks that a link target is a clean absolute path beneath an
// allowed prefix and returns that prefix.
func (p *Publisher) validTarget(target string) (string, error) {
	if !cleanAbs(target) {
		return "", fmt.Errorf("%w: %q is not a clean absolute path", ErrInvalidTarget, target)
	}
	for _, a := range p.cfg.AllowedTargets {
		if target != a && within(target, a) {
			return a, nil
		}
	}
	return "", fmt.Errorf("%w: %q is under no allowed target prefix", ErrInvalidTarget, target)
}

func (p *Publisher) allowedTarget(target string) bool {
	_, err := p.validTarget(target)
	return err == nil
}

// healthCache memoises TargetHealthy per allowed prefix.
type healthCache struct {
	p    *Publisher
	seen map[string]fsmeta.Health
}

func (p *Publisher) newHealthCache() *healthCache {
	return &healthCache{p: p, seen: map[string]fsmeta.Health{}}
}

func (h *healthCache) of(target string) fsmeta.Health {
	if h.p.cfg.TargetHealthy == nil {
		return fsmeta.HealthHealthy
	}
	key, err := h.p.validTarget(target)
	if err != nil {
		key = target // a recorded target from an older configuration
	}
	if v, ok := h.seen[key]; ok {
		return v
	}
	v := h.p.cfg.TargetHealthy(target)
	h.seen[key] = v
	return v
}

// SumContent returns the checksum stored in OwnedFile.Sum.
func SumContent(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func validSum(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

func parentRel(rel string) string {
	i := strings.LastIndexByte(rel, '/')
	if i < 0 {
		return ""
	}
	return rel[:i]
}

// ancestors returns the parent directories of rel, shallowest first,
// excluding the root itself.
func ancestors(rel string) []string {
	var out []string
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			out = append(out, rel[:i])
		}
	}
	return out
}
