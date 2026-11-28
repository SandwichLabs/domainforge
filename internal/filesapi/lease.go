//go:build !js

package filesapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// lease is a project's write lease (docs/playground.md, Writes and
// conflicts; DiskProjects.tla's lease): one at a time, renewed by each
// call carrying it, let go by end or by its TTL running out. Every field
// is read and written under the project's mutex.
type lease struct {
	id      string
	expires time.Time
	timer   *time.Timer
	// temps are the temp files it wrote that it has not yet renamed or
	// removed, with the SHA-256 of what it wrote: on expiry (or end) only
	// those still holding those bytes are removed.
	temps map[string]string
	// dirs are the directories it made (parents of its temps), in the
	// order made: on expiry (or end) those left empty are removed.
	dirs    []string
	creates int   // files and directories it made
	bytes   int64 // bytes it wrote
	done    chan struct{}
}

// ttl is the project's lease life (LeaseTTL; tests shorten it).
func (p *Project) ttl() time.Duration {
	if p.leaseTTL > 0 {
		return p.leaseTTL
	}
	return LeaseTTL
}

// wait is how long a read waits for another command's lease.
func (p *Project) wait() time.Duration {
	if p.leaseWait > 0 {
		return p.leaseWait
	}
	return LeaseWait
}

// live is the project's lease, expiring it first when its TTL ran out.
// Under p.mu.
func (p *Project) live() *lease {
	if l := p.lease; l != nil && !time.Now().Before(l.expires) {
		p.expire(l)
	}
	return p.lease
}

// expire lets l go and removes what it left: its temps still holding its
// bytes, then the directories it made that are empty. Under p.mu.
func (p *Project) expire(l *lease) {
	p.clean(l)
	p.release(l)
}

// clean removes the temp files l wrote that still hold its bytes, never
// through a link, then the directories it made that are left empty,
// deepest first. Anything else is left as it is.
func (p *Project) clean(l *lease) {
	for _, t := range slices.Sorted(maps.Keys(l.temps)) {
		if p.linkAlong(t) != nil {
			continue
		}
		info, err := p.root.Lstat(t)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if sum, err := p.hash(t, info); err == nil && sum == l.temps[t] {
			_ = p.root.Remove(t)
		}
	}
	l.temps = map[string]string{}
	for i := len(l.dirs) - 1; i >= 0; i-- {
		if p.linkAlong(l.dirs[i]) == nil {
			_ = p.root.Remove(l.dirs[i]) // fails, and stays, when not empty
		}
	}
	l.dirs = nil
}

// release lets l go, waking whoever waits for it. Under p.mu.
func (p *Project) release(l *lease) {
	if p.lease != l {
		return
	}
	l.timer.Stop()
	close(l.done)
	p.lease = nil
	p.liveID.Store(nil)
}

// held is the live lease when id is it, renewed; else files.lease_lost.
// Under p.mu.
func (p *Project) held(id string) (*lease, error) {
	l := p.live()
	if l == nil || !sameLease(l.id, id) {
		return nil, leaseLost()
	}
	l.expires = time.Now().Add(p.ttl())
	l.timer.Reset(p.ttl())
	return l, nil
}

func sameLease(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// begin mints a lease. Under p.mu.
func (p *Project) begin() (*lease, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	l := &lease{id: hex.EncodeToString(b[:]), expires: time.Now().Add(p.ttl()), temps: map[string]string{},
		done: make(chan struct{})}
	l.timer = time.AfterFunc(p.ttl(), func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.lease == l && !time.Now().Before(l.expires) {
			p.expire(l)
		}
	})
	p.lease = l
	p.liveID.Store(&l.id)
	return l, nil
}

// lockFree takes p.mu with no lease live but the caller's own (mine, the
// LeaseHeader's value), waiting for another command's lease at most until
// end; then files.busy. While it waits it holds no request slot (it gives
// its own back and takes one again, never waiting, when the lease goes:
// none free is api.busy), so waiting readers never starve the lease's own
// calls. It returns with p.mu held, or an error without it.
func (p *Project) lockFree(ctx context.Context, mine string, end time.Time) error {
	s := slotOf(ctx)
	for {
		p.mu.Lock()
		l := p.live()
		if l == nil || (mine != "" && sameLease(l.id, mine)) {
			if !s.take() {
				p.mu.Unlock()
				return apiguard.Busy("the files API")
			}
			return nil
		}
		done, exp := l.done, l.expires
		p.mu.Unlock()
		left := time.Until(end)
		if left <= 0 {
			return busy()
		}
		s.release()
		p.leaseWaiting.Add(1)
		// Woken when it goes, or at its expiry (live expires it then).
		t := time.NewTimer(min(left, time.Until(exp)+time.Millisecond))
		var gone bool
		select {
		case <-done:
		case <-t.C:
		case <-ctx.Done():
			gone = true
		}
		t.Stop()
		p.leaseWaiting.Add(-1)
		if gone {
			return busy()
		}
	}
}

// The write calls' refusals (contract.md, Files API).

func busy() error {
	return contract.Fail(contract.ExitConflict, CodeBusy,
		"another command (another tab or browser) is writing this project", "run the command again")
}

func leaseLost() error {
	return contract.Fail(contract.ExitConflict, CodeLeaseLost,
		"this call's write lease is not the project's live one: it expired, ended or never began",
		"run the command again")
}

func changed(p, why string) error {
	return contract.Fail(contract.ExitConflict, CodeChanged,
		shown(p)+" changed on disk since this command read it ("+why+")", "run the command again")
}

func link(p string) error {
	return contract.Fail(contract.ExitConflict, CodeLink,
		shown(p)+" is a symbolic link: the playground never writes at or through one", "use the CLI or the TUI")
}

func badPath(p, why string) error {
	return contract.Fail(contract.ExitUsage, CodeBadPath, "the files API refuses the path "+shown(p)+": "+why, "")
}

func tooLarge(what string) error {
	return contract.Fail(contract.ExitUsage, CodeTooLarge, what, "")
}

// writeFailed is an OS failure of a write, naming the relative path only.
func writeFailed(p string, err error) error {
	why := "it could not be written"
	if errors.Is(err, fs.ErrPermission) {
		why = "permission denied"
	}
	return contract.Fail(contract.ExitUnavailable, model.CodeWriteFailed, "cannot write "+shown(p)+": "+why,
		"fix it on disk, then run the command again")
}

// shown is a path as a message shows it: as it is when it is plain (at
// most maxShown bytes, nothing a quote would escape), else quoted and cut
// (textsafe.Echo).
func shown(p string) string {
	if textsafe.Plain(p, maxShown) {
		return p
	}
	return textsafe.Echo(p, maxShown)
}

// maxShown caps the bytes of a path a message repeats.
const maxShown = 200

// pathKind is what a write call may name.
type pathKind int

const (
	pathTemp   pathKind = iota // a temp file's name (write, rename's from)
	pathTarget                 // a file the engine writes (rename's to, a file's remove)
	pathAny                    // remove: a target, or a temp
	pathDir                    // remove of a directory
)

// checkPath refuses a path a write call must not name: not a clean
// relative slash path, over MaxPath or MaxDepth, through a dot directory
// (.git among them) or node_modules, or a dot file that is not a temp's
// name (where allowed) or gen/.manifest. The tree never reads those, so
// the engine never names them.
func checkPath(p string, kind pathKind) error {
	switch {
	case len(p) > MaxPath:
		return badPath(p, "over "+strconv.Itoa(MaxPath)+" bytes")
	case !utf8.ValidString(p) || !fs.ValidPath(p) || p == "." || strings.ContainsRune(p, '\\'):
		return badPath(p, "not a clean relative slash path")
	case strings.Count(p, "/") > MaxDepth:
		return badPath(p, "nested over "+strconv.Itoa(MaxDepth)+" directories deep")
	}
	segs := strings.Split(p, "/")
	for _, s := range segs[:len(segs)-1] {
		if strings.HasPrefix(s, ".") || strings.EqualFold(s, modulesName) {
			return badPath(p, "the playground never writes in a dot directory or node_modules")
		}
	}
	base := segs[len(segs)-1]
	isTemp := temp.MatchString(base)
	switch kind {
	case pathTemp:
		if !isTemp {
			return badPath(p, "a write creates a temp file (.<name>.<16 hex>.tmp) only")
		}
		return nil
	case pathDir:
		if strings.HasPrefix(base, ".") || strings.EqualFold(base, modulesName) {
			return badPath(p, "the playground never removes a dot directory or node_modules")
		}
		return nil
	case pathTarget:
		if isTemp {
			return badPath(p, "a temp file is not a target")
		}
	case pathAny:
		if isTemp {
			return nil
		}
	}
	if strings.HasPrefix(base, ".") && !strings.EqualFold(p, ManifestPath) {
		return badPath(p, "the playground never writes a dot file but gen/.manifest")
	}
	return nil
}

// linkAlong refuses a path through a symbolic link (each of its
// directories and the path itself, Lstat'ed in order, so os.Root never
// follows one), and a directory along it that is something else
// (files.changed). A part that is not there ends the check: nothing under
// it is either.
func (p *Project) linkAlong(rel string) error {
	segs := strings.Split(rel, "/")
	for i := 1; i <= len(segs); i++ {
		pre := strings.Join(segs[:i], "/")
		info, err := p.root.Lstat(pre)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return writeFailed(pre, err)
		case info.Mode()&fs.ModeSymlink != 0:
			return link(pre)
		case i < len(segs) && !info.IsDir():
			return changed(pre, "a file where a directory was")
		}
	}
	return nil
}

// hash reads the regular file rel (info its Lstat) whole, at most MaxFile
// bytes, and returns its SHA-256; a file that is not what info described
// when opened is files.changed.
func (p *Project) hash(rel string, info fs.FileInfo) (string, error) {
	if info.Size() > MaxFile {
		return "", changed(rel, "over "+strconv.Itoa(MaxFile>>20)+" MiB")
	}
	f, err := p.root.OpenFile(rel, os.O_RDONLY|syscallNonblock, 0)
	if err != nil {
		return "", changed(rel, "it cannot be opened")
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !sameStat(info, st) || !st.Mode().IsRegular() {
		return "", changed(rel, "replaced while it was read")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	if err != nil || n != info.Size() {
		return "", changed(rel, "it changed while it was read")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// holds checks that the file rel holds sum: a regular file, not a link.
func (p *Project) holds(rel, sum string) error {
	info, err := p.root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return changed(rel, "it is gone")
	case err != nil:
		return writeFailed(rel, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return link(rel)
	case !info.Mode().IsRegular():
		return changed(rel, "it is not a file")
	}
	got, err := p.hash(rel, info)
	if err != nil {
		return err
	}
	if !hashEqual(got, sum) {
		return changed(rel, "its contents differ")
	}
	return nil
}

func hashEqual(a, b string) bool { return a == strings.ToLower(b) && len(a) == sha256.Size*2 }

// write is an exclusive create of the temp file in.Path under lease l,
// its parent directories made (never through a link).
func (p *Project) write(l *lease, in WriteIn) (WriteOut, error) {
	if err := checkPath(in.Path, pathTemp); err != nil {
		return WriteOut{}, err
	}
	if len(in.Data) > MaxFile {
		return WriteOut{}, tooLarge("a file of " + strconv.Itoa(len(in.Data)) + " bytes is over " + strconv.Itoa(MaxFile>>20) + " MiB")
	}
	if l.creates+1 > MaxLeaseCreates || l.bytes+int64(len(in.Data)) > MaxLeaseBytes {
		return WriteOut{}, tooLarge("one command writes at most " + strconv.Itoa(MaxLeaseCreates) + " files and " +
			strconv.Itoa(MaxLeaseBytes>>20) + " MiB")
	}
	if err := p.linkAlong(in.Path); err != nil {
		return WriteOut{}, err
	}
	if _, err := p.root.Lstat(in.Path); !errors.Is(err, fs.ErrNotExist) {
		return WriteOut{}, changed(in.Path, "something is there")
	}
	if err := p.mkdirs(l, path.Dir(in.Path)); err != nil {
		return WriteOut{}, err
	}
	f, err := p.root.OpenFile(in.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return WriteOut{}, changed(in.Path, "something is there")
	}
	if err != nil {
		return WriteOut{}, writeFailed(in.Path, err)
	}
	_, werr := f.Write(in.Data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = p.root.Remove(in.Path)
		return WriteOut{}, writeFailed(in.Path, werr)
	}
	sum := sha256.Sum256(in.Data)
	h := hex.EncodeToString(sum[:])
	l.temps[in.Path] = h
	l.creates++
	l.bytes += int64(len(in.Data))
	return WriteOut{SHA256: h}, nil
}

// mkdirs makes dir and the directories above it that are not there,
// recording each in l (linkAlong has refused a link along it).
func (p *Project) mkdirs(l *lease, dir string) error {
	if dir == "." {
		return nil
	}
	segs := strings.Split(dir, "/")
	for i := 1; i <= len(segs); i++ {
		pre := strings.Join(segs[:i], "/")
		info, err := p.root.Lstat(pre)
		switch {
		case err == nil && info.IsDir():
			continue
		case err == nil:
			return changed(pre, "a file where a directory was")
		case !errors.Is(err, fs.ErrNotExist):
			return writeFailed(pre, err)
		}
		if l.creates+1 > MaxLeaseCreates {
			return tooLarge("one command makes at most " + strconv.Itoa(MaxLeaseCreates) + " files and directories")
		}
		if err := p.root.Mkdir(pre, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return changed(pre, "made by another writer")
			}
			return writeFailed(pre, err)
		}
		l.dirs = append(l.dirs, pre)
		l.creates++
	}
	return nil
}

// rename moves the temp file in.From, which l wrote and which holds
// in.IfMatch, over in.To, which holds in.ToIfMatch or with in.ToIfAbsent
// is not there. The target's mode is kept. The answer is the target's
// spelling on disk.
func (p *Project) rename(l *lease, in RenameIn) (RenameOut, error) {
	if err := checkPath(in.From, pathTemp); err != nil {
		return RenameOut{}, err
	}
	if err := checkPath(in.To, pathTarget); err != nil {
		return RenameOut{}, err
	}
	if (in.ToIfMatch == "") == !in.ToIfAbsent {
		return RenameOut{}, apiguard.BadRequest("a rename carries to_if_match or to_if_absent, one of them")
	}
	want, ok := l.temps[in.From]
	if !ok {
		return RenameOut{}, badPath(in.From, "not a temp file this lease wrote")
	}
	if df, dt := path.Dir(in.From), path.Dir(in.To); df != dt && (!p.Fold || !strings.EqualFold(df, dt)) {
		return RenameOut{}, badPath(in.To, "a temp file is renamed only in its own directory")
	}
	if err := p.linkAlong(in.From); err != nil {
		return RenameOut{}, err
	}
	if !hashEqual(want, in.IfMatch) {
		return RenameOut{}, changed(in.From, "not the bytes this lease wrote")
	}
	if err := p.holds(in.From, want); err != nil {
		return RenameOut{}, err
	}
	if err := p.linkAlong(in.To); err != nil {
		return RenameOut{}, err
	}
	info, err := p.root.Lstat(in.To)
	switch {
	case in.ToIfAbsent && errors.Is(err, fs.ErrNotExist):
	case in.ToIfAbsent && err == nil:
		return RenameOut{}, changed(in.To, "it was made since")
	case in.ToIfAbsent:
		return RenameOut{}, writeFailed(in.To, err)
	default:
		if err := p.holds(in.To, in.ToIfMatch); err != nil {
			return RenameOut{}, err
		}
		if err := p.root.Chmod(in.From, info.Mode().Perm()); err != nil {
			return RenameOut{}, writeFailed(in.To, err)
		}
	}
	if err := p.root.Rename(in.From, in.To); err != nil {
		return RenameOut{}, writeFailed(in.To, err)
	}
	delete(l.temps, in.From)
	if p.afterRename != nil {
		p.afterRename(p.root, in.To)
	}
	return RenameOut{Path: p.spelling(in.To)}, nil
}

// spelling is rel's base as the disk spells it, on a disk that folds case
// (the name the rename left may be either); else rel.
func (p *Project) spelling(rel string) string {
	if !p.Fold {
		return rel
	}
	dir, base := path.Split(rel)
	d := strings.TrimSuffix(dir, "/")
	if d == "" {
		d = "."
	}
	f, err := p.root.Open(d)
	if err != nil {
		return rel
	}
	defer func() { _ = f.Close() }()
	folded := ""
	for seen := 0; seen < 2*MaxEntries; {
		batch, err := f.ReadDir(dirBatch)
		for _, e := range batch {
			seen++
			switch n := e.Name(); {
			case n == base:
				return rel
			case folded == "" && strings.EqualFold(n, base):
				folded = n
			}
		}
		if err != nil || len(batch) == 0 {
			break
		}
	}
	if folded == "" {
		return rel
	}
	return dir + folded
}

// remove deletes in.Path: a file holding in.IfMatch, or with in.Dir an
// empty directory. A temp file is removed only when l wrote it.
func (p *Project) remove(l *lease, in RemoveIn) error {
	kind := pathAny
	if in.Dir {
		kind = pathDir
	}
	if err := checkPath(in.Path, kind); err != nil {
		return err
	}
	if err := p.linkAlong(in.Path); err != nil {
		return err
	}
	if in.Dir {
		info, err := p.root.Lstat(in.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return changed(in.Path, "it is gone")
		case err != nil:
			return writeFailed(in.Path, err)
		case !info.IsDir():
			return changed(in.Path, "it is not a directory")
		}
		if err := p.root.Remove(in.Path); err != nil {
			return changed(in.Path, "it is not empty")
		}
		return nil
	}
	if in.IfMatch == "" {
		return apiguard.BadRequest("removing a file carries if_match")
	}
	if want, ok := l.temps[in.Path]; IsTemp(in.Path) && (!ok || !hashEqual(want, in.IfMatch)) {
		return badPath(in.Path, "not a temp file this lease wrote")
	}
	if err := p.holds(in.Path, in.IfMatch); err != nil {
		return err
	}
	if err := p.root.Remove(in.Path); err != nil {
		return writeFailed(in.Path, err)
	}
	delete(l.temps, in.Path)
	return nil
}
