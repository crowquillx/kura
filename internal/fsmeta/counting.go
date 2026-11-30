package fsmeta

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"
	"time"
)

// OpStats counts one operation.
type OpStats struct {
	Calls    uint64
	Errors   uint64        // every non-nil error, including the two below
	NotExist uint64        // errors matching fs.ErrNotExist
	Timeouts uint64        // errors matching ErrTimeout or context.DeadlineExceeded
	Latency  time.Duration // total time spent in the operation
}

// Stats is a copy of a Counting wrapper's counters.
type Stats struct {
	ReadDir  OpStats
	Lstat    OpStats
	Stat     OpStats
	Readlink OpStats
	// ContentOpens and ContentBytesRead are always 0. Nothing in this
	// package can increment them, because FS has no content operation. They
	// exist so a metrics endpoint can report the guarantee as a number.
	ContentOpens     uint64
	ContentBytesRead uint64
}

// MetadataCalls is the total number of calls across all operations.
func (s Stats) MetadataCalls() uint64 {
	return s.ReadDir.Calls + s.Lstat.Calls + s.Stat.Calls + s.Readlink.Calls
}

type opCounters struct {
	calls, errs, notExist, timeouts, nanos atomic.Uint64
}

func (c *opCounters) record(start time.Time, err error) {
	c.calls.Add(1)
	c.nanos.Add(uint64(time.Since(start)))
	if err == nil {
		return
	}
	c.errs.Add(1)
	switch {
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		c.timeouts.Add(1)
	case errors.Is(err, fs.ErrNotExist):
		c.notExist.Add(1)
	}
}

func (c *opCounters) snapshot() OpStats {
	return OpStats{
		Calls:    c.calls.Load(),
		Errors:   c.errs.Load(),
		NotExist: c.notExist.Load(),
		Timeouts: c.timeouts.Load(),
		Latency:  time.Duration(c.nanos.Load()),
	}
}

// Counting wraps an FS and counts every call. It is safe for concurrent use.
type Counting struct {
	fs                             FS
	readdir, lstat, stat, readlink opCounters
	// Never written. See Stats.ContentOpens.
	contentOpens, contentBytesRead atomic.Uint64
}

// NewCounting wraps inner.
func NewCounting(inner FS) *Counting { return &Counting{fs: inner} }

// Snapshot returns a copy of the counters.
func (c *Counting) Snapshot() Stats {
	return Stats{
		ReadDir:          c.readdir.snapshot(),
		Lstat:            c.lstat.snapshot(),
		Stat:             c.stat.snapshot(),
		Readlink:         c.readlink.snapshot(),
		ContentOpens:     c.contentOpens.Load(),
		ContentBytesRead: c.contentBytesRead.Load(),
	}
}

func (c *Counting) ReadDir(ctx context.Context, path string) ([]Entry, error) {
	start := time.Now()
	v, err := c.fs.ReadDir(ctx, path)
	c.readdir.record(start, err)
	return v, err
}

func (c *Counting) Lstat(ctx context.Context, path string) (Info, error) {
	start := time.Now()
	v, err := c.fs.Lstat(ctx, path)
	c.lstat.record(start, err)
	return v, err
}

func (c *Counting) Stat(ctx context.Context, path string) (Info, error) {
	start := time.Now()
	v, err := c.fs.Stat(ctx, path)
	c.stat.record(start, err)
	return v, err
}

func (c *Counting) Readlink(ctx context.Context, path string) (string, error) {
	start := time.Now()
	v, err := c.fs.Readlink(ctx, path)
	c.readlink.record(start, err)
	return v, err
}
