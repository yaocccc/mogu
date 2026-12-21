package pi

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

func (d *Driver) DiscoveryNamespace() string { return d.root }

// A new or offline agent may not have a sessions directory. Empty is a
// valid first scan, but does not match a previously authenticated root.
func (d *Driver) DiscoveryFingerprint(ctx context.Context) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	st, err := d.rootInfo()
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fileIdentity(st)
}

// All discovery paths authenticate both directories without following links.
// Only an initial scan can treat absence as an empty store.
func (d *Driver) rootInfo() (os.FileInfo, error) {
	var st os.FileInfo
	for _, path := range []string{d.cfg.AgentDir, d.root} {
		var err error
		st, err = os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, driver.ErrHistory
		}
	}
	return st, nil
}

type discovered struct {
	info  os.FileInfo
	hdr   session.Header
	meta  driver.Metadata
	shell bool
}

// A header is bounded, and discovery never decodes the first prompt or scans
// the tail. Keep read-ahead small even if the session has a huge first item.
func (d *Driver) inspectDiscovery(rel string) (discovered, error) {
	return d.inspectMetadata(rel, false)
}

func (d *Driver) inspectMetadata(rel string, live bool) (discovered, error) {
	f, st, e := d.openFile(rel)
	if e != nil {
		return discovered{}, e
	}
	defer f.Close()
	v := discovered{info: st}
	if st.Size() == 0 {
		v.shell = true
		return v, nil
	}
	r := bufio.NewReaderSize(f, 512)
	if !live && foreignRecord(r) {
		v.shell = true
	} else {
		v.hdr, e = header(r)
		if e != nil {
			if live || v.hdr.Type == "" || v.hdr.Type == "session" {
				return discovered{}, e
			}
			v.shell = true
		}
	}
	if !v.shell {
		pos, e := f.Seek(0, io.SeekCurrent)
		if e != nil {
			return discovered{}, e
		}
		v.shell = pos-int64(r.Buffered()) >= st.Size()
		k, e := d.key(rel, v.hdr.ID, st)
		if e != nil {
			return discovered{}, e
		}
		v.meta = driver.Metadata{Key: k, CWD: v.hdr.Cwd}
	}
	current, e := os.Lstat(filepath.Join(d.root, rel))
	if e != nil {
		return discovered{}, e
	}
	// Discovery caches an exact stamp. A live creator authenticates only
	// the inode and header: an append by the active writer isn't drift.
	if !current.Mode().IsRegular() || !os.SameFile(st, current) || current.Size() < st.Size() || !live && (current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime())) {
		return discovered{}, driver.ErrHistory
	}
	v.info = current
	return v, nil
}

// Some JSONL streams identify a different format before a large payload.
// Inspect just the first buffer without consuming it. If uncertain, always
// defer to the bounded Pi header reader, including its corruption checks.
func foreignRecord(r *bufio.Reader) bool {
	prefix, err := r.Peek(r.Size())
	line, _, complete := bytes.Cut(prefix, []byte{'\n'})
	if complete || err == io.EOF {
		// A small record without any session fields is not a Pi header.
		if bytes.Contains(line, []byte(`"type":"session"`)) {
			return false // common native header: decode only once
		}
		var fields *struct{ Type, ID, Cwd, ParentSession, MoguFork json.RawMessage }
		return json.Unmarshal(line, &fields) == nil && fields != nil && fields.Type == nil &&
			fields.ID == nil && fields.Cwd == nil && fields.ParentSession == nil && fields.MoguFork == nil
	}
	kind := prefixRecordType(line)
	return kind != "" && kind != "session"
}

// Look only at complete top-level fields. A large value can truncate the
// prefix, and nested objects may have their own unrelated type.
func prefixRecordType(line []byte) string {
	d := json.NewDecoder(bytes.NewReader(line))
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return ""
	}
	var skip json.RawMessage
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ""
		}
		if key == "type" {
			var kind string
			if d.Decode(&kind) == nil {
				return kind
			}
			return ""
		}
		if d.Decode(&skip) != nil {
			return ""
		}
	}
	return ""
}

// CreatedMetadata checks the inode captured at startup,
// the live get_state receipt and the durable header on that very file. A blank
// file (Pi has not saved yet) or a header-only shell is not publishable.
func (d *Driver) CreatedMetadata(ctx context.Context, rel, liveID, cwd string, selected os.FileInfo) (driver.Metadata, bool, error) {
	if err := ctx.Err(); err != nil {
		return driver.Metadata{}, false, err
	}
	if selected == nil || selected.Size() != 0 || liveID == "" || !validRelative(rel) {
		return driver.Metadata{}, false, driver.ErrHistory
	}
	v, err := d.inspectMetadata(rel, true)
	if err != nil {
		return driver.Metadata{}, false, err
	}
	if !shared.SingleLink(v.info) || !os.SameFile(selected, v.info) || v.info.Size() != 0 && (v.hdr.Type != "session" || v.hdr.ID != liveID || !filepath.IsAbs(v.hdr.Cwd) || filepath.Clean(v.hdr.Cwd) != cwd) {
		return driver.Metadata{}, false, driver.ErrHistory
	}
	if v.info.Size() == 0 {
		// get_state and the selected empty inode identify this writer, not
		// a publishable history. Retain that response across the first write.
		k, err := d.key(rel, liveID, v.info)
		return driver.Metadata{Key: k, CWD: cwd}, false, err
	}
	return v.meta, !v.shell, nil
}

// ProbeMetadata authenticates a specific locator without opening an execution
// binding or loading history. Loss of the entire root or inode replacement is
// not affirmative evidence that this individual native session was deleted.
func (d *Driver) ProbeMetadata(ctx context.Context, k driver.NativeKey) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	_, rel, e := d.locator(k)
	if e != nil {
		return e
	}
	// Check the chain from the trusted root outwards. If openFile returns
	// ENOENT below a dangling ancestor link that is NOT proof of absence.
	before, e := d.probeRoot(rel)
	if e != nil {
		return e
	}
	h, st, e := d.inspect(rel)
	after, rootErr := d.probeRoot(rel)
	if rootErr != nil || !os.SameFile(before, after) {
		return driver.ErrHistory
	}
	if e != nil {
		return e
	}
	if !d.matches(k, rel, h.ID, st) {
		return driver.ErrHistory
	}
	return nil
}

func (d *Driver) probeRoot(rel string) (os.FileInfo, error) {
	root, e := d.rootInfo()
	if e == driver.ErrHistory {
		return nil, e
	}
	if e != nil {
		return nil, errors.Join(driver.ErrHistory, e)
	}
	p := d.root
	for v := range strings.SplitSeq(filepath.Dir(rel), string(filepath.Separator)) {
		p = filepath.Join(p, v)
		st, e := os.Lstat(p)
		if errors.Is(e, fs.ErrNotExist) {
			break
		}
		if e != nil {
			return nil, e
		}
		if !st.IsDir() {
			return nil, driver.ErrHistory
		}
	}
	return root, nil
}

// walkFiles enumerates only the configured root, never follows archive links,
// and verifies root identity. Stateless Discover can skip entire subtrees up
// to its cursor. The daemon's incremental walker does not walk a prefix twice.
func (d *Driver) walkFiles(ctx context.Context, cursor string, visit func(string, fs.DirEntry) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if cursor != "" && !validRelative(cursor) {
		return errors.New("invalid Pi discovery cursor")
	}
	st, e := d.rootInfo()
	if errors.Is(e, fs.ErrNotExist) && cursor == "" {
		return nil
	}
	if e != nil {
		return e
	}
	root, e := os.OpenRoot(d.root)
	if e != nil {
		return e
	}
	defer root.Close()
	opened, e := root.Stat(".")
	if e != nil || !os.SameFile(st, opened) {
		return driver.ErrHistory
	}
	target := filepath.ToSlash(cursor)
	resume := cursor == ""
	var partial error
	e = fs.WalkDir(root.FS(), ".", func(path string, de fs.DirEntry, walkErr error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if walkErr != nil {
			partial = cmp.Or(partial, walkErr)
			return nil
		}
		if !resume {
			if path == target {
				resume = de.Type().IsRegular()
				return nil
			}
			if de.IsDir() && path != "." && !strings.HasPrefix(target, path+"/") {
				// While seeking we only need the cursor's ancestors. A
				// disappeared cursor is an incomplete scan, not end of list.
				return fs.SkipDir
			}
			return nil
		}
		if de.IsDir() || !de.Type().IsRegular() || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		return visit(filepath.FromSlash(path), de)
	})
	if e != nil {
		return e
	}
	if partial != nil {
		return partial
	}
	after, e := os.Lstat(d.root)
	if e != nil || !os.SameFile(st, after) || !resume {
		return driver.ErrHistory
	}
	return nil
}
func (d *Driver) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	var out driver.Page
	last := ""
	e := d.walkFiles(ctx, cursor, func(rel string, _ fs.DirEntry) error {
		if len(out.Entries) == pageSize {
			out.Next = last
			return fs.SkipAll
		}
		v, e := d.inspectDiscovery(rel)
		if e != nil {
			return e
		}
		if !v.shell {
			out.Entries = append(out.Entries, v.meta)
			last = rel
		}
		return nil
	})
	return out, e
}

// NewMetadataWalk returns an incremental reader owned by one discovery worker.
// No process-global cache, page leases, open descriptors or disk cache; the
// only cached payload is header metadata. A canceled/failed pass cannot evict
// previously verified headers. The cache is never used to authorize a writer.
func (d *Driver) NewMetadataWalk() func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error {
	return d.metadataWalk(d.inspectDiscovery)
}
func (d *Driver) metadataWalk(inspect func(string) (discovered, error)) func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error {
	var cache map[string]discovered
	return func(ctx context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		next := make(map[string]discovered, len(cache))
		var forks []discovered
		var partial error
		e := d.walkFiles(ctx, "", func(rel string, de fs.DirEntry) error {
			st, e := de.Info()
			if e == nil {
				old, ok := cache[rel]
				v := old
				if !ok || !shared.SameFileVersion(st, v.info) || !reflect.DeepEqual(st.Sys(), v.info.Sys()) {
					v, e = inspect(rel)
					if e == nil && !os.SameFile(st, v.info) {
						e = driver.ErrHistory
					}
					// Metadata-only drift (e.g. atime from a title read) re-verifies
					// the header but keeps the title of an unchanged version.
					if ok && (e != nil || !shared.SameFileVersion(old.info, v.info) || v.meta != old.meta) {
						d.titles.Forget(old.meta.Key)
					}
				}
				if e == nil {
					next[rel] = v
					if v.shell {
						return nil
					}
					if v.hdr.Fork != nil && v.hdr.Fork.Version == 1 && v.hdr.Fork.SourceID != "" && filepath.IsAbs(v.hdr.ParentSession) && filepath.Clean(v.hdr.ParentSession) == v.hdr.ParentSession {
						forks = append(forks, v)
						return nil
					}
					return visit(v.meta, v.info.ModTime().UnixMilli(), nil)
				}
			}
			partial = cmp.Or(partial, e)
			return nil
		})
		if e != nil {
			return e
		}
		for _, v := range forks {
			if e = ctx.Err(); e != nil {
				return e
			}
			var parent *driver.NativeKey
			if rel, e := filepath.Rel(d.root, v.hdr.ParentSession); e == nil && validRelative(rel) {
				p, ok := next[rel]
				if ok && !p.shell && p.meta.Key.ID == v.hdr.Fork.SourceID && p.meta.Key != v.meta.Key {
					parent = &p.meta.Key
				}
			}
			if e = visit(v.meta, v.info.ModTime().UnixMilli(), parent); e != nil {
				return e
			}
		}
		if partial == nil {
			cache = next
		}
		return partial
	}
}
