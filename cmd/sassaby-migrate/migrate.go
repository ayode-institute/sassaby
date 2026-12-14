// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
)

// fuseSuperMagic identifies a FUSE filesystem. Converting through a mounted
// view would rewrite the mount's virtual files instead of the backing store.
const fuseSuperMagic = 0x65735546

// tempPrefix names this tool's temporaries. Entries carrying it are the only
// files the run will delete without converting them first.
const tempPrefix = ".sassaby-migrate-"

var tempSerial atomic.Uint64

// Options selects a migration run.
type Options struct {
	Dir      string
	Apply    bool
	MaxBytes int64
	Quiet    bool
	Out      io.Writer
}

// Summary counts the disposition of every candidate file.
type Summary struct {
	Migrated int
	Already  int
	Refused  int
	Ignored  int
	Removed  int
	Bytes    int64
}

// disposition is what the run decided for one file.
type disposition int

const (
	migrate disposition = iota
	already
	refuse
	ignore
)

type migrator struct {
	opts Options
	root string
	sum  Summary
}

// Run converts every table under opts.Dir to the attribute format. The tree's
// exclusive lock is held for the whole run, so a Sassaby instance serving this
// store must be stopped first: it takes the same lock while mounted.
func Run(opts Options) (Summary, error) {
	var sum Summary
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.MaxBytes <= 0 {
		return sum, errors.New("--max-bytes must be positive")
	}
	root, e := filepath.Abs(opts.Dir)
	if e != nil {
		return sum, e
	}
	info, e := os.Stat(root)
	if e != nil {
		return sum, e
	}
	if !info.IsDir() {
		return sum, fmt.Errorf("%s is not a directory", root)
	}
	var st unix.Statfs_t
	if e = unix.Statfs(root, &st); e != nil {
		return sum, e
	}
	if st.Type == fuseSuperMagic {
		return sum, fmt.Errorf("%s is a FUSE mount; convert the backing directory, not the mounted view", root)
	}
	lock, e := os.Open(root)
	if e != nil {
		return sum, e
	}
	defer lock.Close()
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return sum, fmt.Errorf("lock %s: %w; stop the Sassaby instance serving this store", root, e)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()

	m := &migrator{opts: opts, root: root}
	e = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			m.refuse(path, "cannot read entry: "+walkErr.Error())
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, tempPrefix) {
			m.temporary(path)
			return nil
		}
		if !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		m.table(path, entry)
		return nil
	})
	if e != nil {
		return m.sum, e
	}
	return m.sum, nil
}

// table inspects one candidate backing file and converts it when asked to.
func (m *migrator) table(path string, entry fs.DirEntry) {
	name := entry.Name()
	base := strings.TrimSuffix(name, ".jsonl")
	ref, e := reference.Parse(base)
	if e != nil || ref.Selected() || ref.Version != "" {
		m.ignored(path, "not a table name")
		return
	}
	info, e := entry.Info()
	if e != nil {
		m.refuse(path, "cannot inspect: "+e.Error())
		return
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		m.ignored(path, "symbolic link (not followed)")
		return
	}
	if !info.Mode().IsRegular() {
		m.ignored(path, "not a regular file")
		return
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		// Replacing the directory entry would leave every other link on the
		// legacy format, which the store will refuse.
		m.refuse(path, "hard-linked file")
		return
	}
	if info.Size() > m.opts.MaxBytes {
		m.refuse(path, fmt.Sprintf("exceeds --max-bytes (%d > %d)", info.Size(), m.opts.MaxBytes))
		return
	}
	f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		m.refuse(path, "cannot open: "+e.Error())
		return
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, m.opts.MaxBytes+1))
	if e != nil {
		m.refuse(path, "cannot read: "+e.Error())
		return
	}
	if int64(len(data)) > m.opts.MaxBytes {
		m.refuse(path, fmt.Sprintf("exceeds --max-bytes (%d > %d)", len(data), m.opts.MaxBytes))
		return
	}
	content, meta, state, reason := inspect(f, data)
	switch state {
	case already:
		m.sum.Already++
	case ignore:
		m.ignored(path, reason)
	case refuse:
		m.refuse(path, reason)
	case migrate:
		if !m.opts.Apply {
			m.sum.Migrated++
			m.sum.Bytes += int64(len(content))
			m.report("would", path, fmt.Sprintf("%d records, %d bytes, version %s", meta.Count, len(content), meta.Version))
			return
		}
		if e := m.convert(path, f, info, content, meta); e != nil {
			m.refuse(path, e.Error())
			return
		}
		m.sum.Migrated++
		m.sum.Bytes += int64(len(content))
		m.report("migrated", path, fmt.Sprintf("%d records, %d bytes, version %s", meta.Count, len(content), meta.Version))
	}
}

// inspect classifies one table without changing it, returning the bytes the
// converted table holds.
func inspect(f *os.File, data []byte) ([]byte, tablemeta.Meta, disposition, string) {
	meta, e := tablemeta.Get(f)
	if e == nil {
		switch {
		case meta.Length != int64(len(data)):
			return nil, meta, refuse, fmt.Sprintf("attribute length %d does not match file size %d; the file changed outside the store", meta.Length, len(data))
		case meta.Version != tablemeta.Version(data):
			return nil, meta, refuse, "attribute version does not match content"
		case meta.Count != tablemeta.Count(data):
			return nil, meta, refuse, fmt.Sprintf("attribute count %d does not match %d records", meta.Count, tablemeta.Count(data))
		}
		return nil, meta, already, ""
	}
	if !errors.Is(e, tablemeta.ErrAbsent) {
		return nil, tablemeta.Meta{}, refuse, e.Error()
	}
	if legacy, token, ok := legacyTrailer(data); ok {
		// The token must describe the content it is attached to. A mismatch
		// means the file was edited outside the store, so the conversion
		// cannot preserve the version a client may be holding.
		if got := tablemeta.Version(legacy); got != token {
			return nil, tablemeta.Meta{}, refuse, fmt.Sprintf("legacy version %s does not match content %s", token, got)
		}
		return legacy, tablemeta.Meta{Version: token, Length: int64(len(legacy)), Count: tablemeta.Count(legacy)}, migrate, ""
	}
	// No attribute and no trailing metadata record: accept the file only if it
	// is already canonical, so the version we mint describes canonical bytes.
	values, e := jsonvalue.Parse(data)
	if e != nil {
		return nil, tablemeta.Meta{}, refuse, "no metadata attribute and content is not valid JSON: " + e.Error()
	}
	if !bytes.Equal(jsonvalue.Lines(values), data) {
		return nil, tablemeta.Meta{}, refuse, "no metadata attribute and content is not canonical JSON Lines"
	}
	return data, tablemeta.Meta{Version: tablemeta.Version(data), Length: int64(len(data)), Count: int64(len(values))}, migrate, ""
}

// legacyTrailer splits a trailing system metadata record from the data region.
func legacyTrailer(b []byte) ([]byte, string, bool) {
	trim := bytes.TrimSuffix(b, []byte{'\n'})
	i := bytes.LastIndexByte(trim, '\n')
	line := trim[i+1:]
	v := jsonvalue.Version(line)
	if v == "" {
		return nil, "", false
	}
	return trim[:i+1], v, true
}

// convert writes the converted file beside the original and publishes it with
// a single rename, carrying the attribute on the inode that the rename moves.
func (m *migrator) convert(path string, old *os.File, info os.FileInfo, data []byte, meta tablemeta.Meta) error {
	dir := filepath.Dir(path)
	temp := filepath.Join(dir, tempPrefix+strconv.Itoa(os.Getpid())+"-"+strconv.FormatUint(tempSerial.Add(1), 10))
	f, e := os.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return fmt.Errorf("create temporary file: %w", e)
	}
	published := false
	defer func() {
		_ = f.Close()
		if !published {
			_ = os.Remove(temp)
		}
	}()
	if _, e = f.Write(data); e != nil {
		return fmt.Errorf("write temporary file: %w", e)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if e = f.Chown(int(st.Uid), int(st.Gid)); e != nil {
			return fmt.Errorf("preserve owner: %w", e)
		}
	}
	if e = f.Chmod(info.Mode().Perm()); e != nil {
		return fmt.Errorf("preserve mode: %w", e)
	}
	if e = copyExtraAttributes(int(old.Fd()), int(f.Fd())); e != nil {
		return fmt.Errorf("preserve extended attributes: %w", e)
	}
	if e = tablemeta.Set(f, meta); e != nil {
		// Refuse rather than publish content whose version could not be recorded.
		if errors.Is(e, unix.ENOTSUP) || errors.Is(e, unix.EOPNOTSUPP) {
			return fmt.Errorf("%w; the filesystem does not accept %s", e, tablemeta.Attr)
		}
		return e
	}
	if e = f.Sync(); e != nil {
		return fmt.Errorf("sync temporary file: %w", e)
	}
	if e = f.Close(); e != nil {
		return fmt.Errorf("close temporary file: %w", e)
	}
	if e = os.Rename(temp, path); e != nil {
		return fmt.Errorf("publish: %w", e)
	}
	published = true
	return syncDir(dir)
}

// copyExtraAttributes preserves every attribute other than the one this tool
// owns, so ACLs and other recorded metadata survive the rewrite.
func copyExtraAttributes(oldFd, newFd int) error {
	n, e := unix.Flistxattr(oldFd, nil)
	if e != nil {
		if errors.Is(e, unix.ENOTSUP) || errors.Is(e, unix.EOPNOTSUPP) {
			return nil
		}
		return e
	}
	names := make([]byte, n)
	if n, e = unix.Flistxattr(oldFd, names); e != nil {
		return e
	}
	for _, name := range strings.Split(string(names[:n]), "\x00") {
		if name == "" || name == tablemeta.Attr {
			continue
		}
		size, e := unix.Fgetxattr(oldFd, name, nil)
		if e != nil {
			return e
		}
		value := make([]byte, size)
		if size, e = unix.Fgetxattr(oldFd, name, value); e != nil {
			return e
		}
		if e = unix.Fsetxattr(newFd, name, value[:size], 0); e != nil {
			return e
		}
	}
	return nil
}

func syncDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

// temporary removes a leftover from an interrupted run. The prefix is unique to
// this tool, so no file that carries it belongs to the store.
func (m *migrator) temporary(path string) {
	if !m.opts.Apply {
		m.report("stale", path, "temporary file would be removed")
		return
	}
	if e := os.Remove(path); e != nil {
		m.refuse(path, "cannot remove temporary file: "+e.Error())
		return
	}
	m.sum.Removed++
	m.report("stale", path, "temporary file removed")
}

func (m *migrator) refuse(path, reason string) {
	m.sum.Refused++
	m.report("refused", path, reason)
}

func (m *migrator) ignored(path, reason string) {
	m.sum.Ignored++
	m.report("ignored", path, reason)
}

func (m *migrator) report(verb, path, detail string) {
	if m.opts.Quiet && (verb == "migrated" || verb == "would" || verb == "ignored" || verb == "stale") {
		return
	}
	rel, e := filepath.Rel(m.root, path)
	if e != nil {
		rel = path
	}
	fmt.Fprintf(m.opts.Out, "%-8s %s  %s\n", verb, rel, detail)
}
