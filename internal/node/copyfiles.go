package node

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"livemirror/internal/fetcher"
	"livemirror/internal/pathutil"
	"livemirror/internal/store"
)

const (
	copyWorkers = 4
	copyPage    = 500
)

// CopyState is the progress of copying the cached files to a node.
type CopyState struct {
	State      string     `json:"state"` // scanning | running | done | stopped | failed
	Files      int        `json:"files"`
	FilesDone  int        `json:"files_done"`
	Skipped    int        `json:"skipped"`
	Bytes      int64      `json:"bytes"`
	BytesDone  int64      `json:"bytes_done"`
	Present    int        `json:"present"` // the node had these already
	NoSpace    bool       `json:"no_space,omitempty"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type copyJob struct {
	mu     sync.Mutex
	st     CopyState
	cancel context.CancelFunc
}

func (j *copyJob) view() *CopyState {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	c := j.st
	return &c
}

func (j *copyJob) running() bool {
	v := j.view()
	return v != nil && v.FinishedAt == nil
}

func (j *copyJob) update(f func(*CopyState)) {
	j.mu.Lock()
	f(&j.st)
	j.mu.Unlock()
}

type copyItem struct {
	mirror string
	root   string
	info   FileInfo
	used   time.Time
}

var errStopped = errors.New("stopped")

// runCopy sends every cached file the node lacks, the most recently used
// first, so an interrupted or partial copy is still the useful part.
func (m *Manager) runCopy(ctx context.Context, lv *live, n store.Node, j *copyJob, limit int64) {
	err := m.copyFiles(ctx, lv, n, j, limit)
	now := time.Now()
	j.update(func(s *CopyState) {
		s.FinishedAt = &now
		switch {
		case ctx.Err() != nil:
			s.State = "stopped"
		case err != nil:
			s.State, s.Error = "failed", err.Error()
		default:
			s.State = "done"
		}
	})
	v := j.view()
	m.Log.Info("copy of cached files ended", "node", n.Name, "state", v.State, "files", v.FilesDone, "bytes", v.BytesDone,
		"skipped", v.Skipped, "err", err)
	// A restart of this daemon goes on with the copy; an admin's stop does not.
	if m.ctx.Err() == nil {
		m.setOptions(n.ID, func(o *options) { o.CopyPending = false })
		lv.poke() // show the new number of files
	}
}

func (m *Manager) copyFiles(ctx context.Context, lv *live, n store.Node, j *copyJob, limit int64) error {
	c, err := m.client(ctx, lv, n)
	if err != nil {
		return err
	}
	items, err := m.missingFiles(ctx, c, j)
	if err != nil {
		return err
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].used.After(items[b].used) })
	j.update(func(s *CopyState) { s.State = "running" })

	limiter := fetcher.NewLimiter(limit)
	var fullMu sync.Mutex
	full := map[string]bool{} // mirrors without room on the node
	work := make(chan copyItem)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for range copyWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range work {
				fullMu.Lock()
				skip := full[it.mirror]
				fullMu.Unlock()
				if !skip {
					var sent int64 // of this file; a large one shows its progress
					err := m.copyOne(ctx, c, it, limiter, func(n int) {
						sent += int64(n)
						j.update(func(s *CopyState) { s.BytesDone += int64(n) })
					})
					if err != nil {
						j.update(func(s *CopyState) { s.BytesDone -= sent })
					}
					var ce *channelError
					switch {
					case err == nil:
						j.update(func(s *CopyState) { s.FilesDone++; s.BytesDone += it.info.Size - sent })
						continue
					case ctx.Err() != nil:
						return
					case errors.As(err, &ce) && ce.Status == http.StatusInsufficientStorage:
						fullMu.Lock()
						full[it.mirror] = true
						fullMu.Unlock()
						j.update(func(s *CopyState) { s.NoSpace = true })
					case !errors.As(err, &ce) && !errors.Is(err, os.ErrNotExist):
						cancel(err) // the connection failed, not the file
						return
					}
				}
				j.update(func(s *CopyState) { s.Skipped++ })
			}
		}()
	}
feed:
	for _, it := range items {
		select {
		case work <- it:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return nil
}

func (m *Manager) missingFiles(ctx context.Context, c *client, j *copyJob) ([]copyItem, error) {
	mirrors, err := m.Store.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	var items []copyItem
	for _, mir := range mirrors {
		if !mir.Enabled {
			continue
		}
		for offset := 0; ; offset += copyPage {
			files, _, err := m.Store.ListFiles(ctx, store.FileFilter{MirrorID: mir.ID, Sort: "path", Limit: copyPage, Offset: offset})
			if err != nil {
				return nil, err
			}
			infos := make([]FileInfo, len(files))
			for i, f := range files {
				infos[i] = FileInfo{Path: f.Path, Size: f.Size, ETag: f.ETag, ContentType: f.ContentType}
				if f.LastModified != nil {
					infos[i].LastModified = *f.LastModified
				}
			}
			if len(infos) > 0 {
				want, err := c.missing(ctx, mir.ID, infos)
				if err != nil {
					return nil, err
				}
				if err := checkWant(want, len(files)); err != nil {
					return nil, err
				}
				for _, i := range want {
					// An edit belongs to this server, like the lock that keeps it.
					if mir.Policy(files[i].Path).NoStore || files[i].EditedAt != nil {
						continue
					}
					it := copyItem{mirror: mir.ID, root: mir.Root, info: infos[i], used: files[i].FetchedAt}
					if a := files[i].LastAccessAt; a != nil && a.After(it.used) {
						it.used = *a
					}
					items = append(items, it)
					j.update(func(s *CopyState) { s.Files++; s.Bytes += it.info.Size })
				}
				j.update(func(s *CopyState) { s.Present += len(infos) - len(want) })
			}
			if len(files) < copyPage {
				break
			}
		}
	}
	return items, nil
}

// checkWant: a node names each of the n files at most once, in order. Any
// other answer could make the list of this server grow without end.
func checkWant(want []int, n int) error {
	last := -1
	for _, i := range want {
		if i <= last || i >= n {
			return errors.New("the node gave an invalid list of missing files")
		}
		last = i
	}
	return nil
}

func (m *Manager) copyOne(ctx context.Context, c *client, it copyItem, limiter *rate.Limiter, sent func(int)) error {
	name, err := pathutil.FSPath(it.root, it.info.Path)
	if err != nil {
		return err
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return os.ErrNotExist
	}
	info := it.info
	info.Size, info.LastModified = st.Size(), st.ModTime() // what is really sent
	return c.putFile(ctx, it.mirror, info, readerFunc(func(p []byte) (int, error) {
		if limiter != nil {
			p = p[:min(len(p), limiter.Burst())]
		}
		n, err := f.Read(p)
		if n > 0 && limiter != nil {
			if werr := limiter.WaitN(ctx, n); werr != nil {
				return n, werr
			}
		}
		if n > 0 {
			sent(n)
		}
		return n, err
	}))
}
