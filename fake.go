package scopus

import (
	"context"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// FakeAPI is an in-memory API for tests of applications that install the
// package. Install it with Config.API. It is safe for concurrent use.
//
// Unknown authors return ErrNotFound from AuthorMetrics and no works from
// WorkPages. An abstract that is not set returns the summary unchanged.
type FakeAPI struct {
	mu        sync.Mutex
	metrics   map[string]AuthorMetrics
	works     map[string][]Work
	abstracts map[string]Work
	errs      map[string]error
	pageSize  int
	calls     []string
}

var _ API = (*FakeAPI)(nil)

// NewFakeAPI returns an empty fake that serves pages of pageSize works
// (DefaultPageSize when pageSize is not positive).
func NewFakeAPI(pageSize int) *FakeAPI {
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	return &FakeAPI{
		metrics:   map[string]AuthorMetrics{},
		works:     map[string][]Work{},
		abstracts: map[string]Work{},
		errs:      map[string]error{},
		pageSize:  pageSize,
	}
}

// SetMetrics sets the metrics returned for an author.
func (f *FakeAPI) SetMetrics(authorID string, metrics AuthorMetrics) *FakeAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metrics[authorID] = metrics
	return f
}

// SetWorks sets the search results of an author.
func (f *FakeAPI) SetWorks(authorID string, works ...Work) *FakeAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.works[authorID] = slices.Clone(works)
	return f
}

// SetAbstract sets the detailed record returned for work.EID.
func (f *FakeAPI) SetAbstract(work Work) *FakeAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.abstracts[work.EID] = work
	return f
}

// Fail makes a call fail with err. The key is "metrics:<authorID>",
// "search:<authorID>:<start>" or "abstract:<eid>". A nil err removes the
// failure.
func (f *FakeAPI) Fail(key string, err error) *FakeAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.errs, key)
	} else {
		f.errs[key] = err
	}
	return f
}

// Calls returns the calls made so far, using the keys described at Fail.
func (f *FakeAPI) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *FakeAPI) record(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, key)
	return f.errs[key]
}

// AuthorMetrics implements API.
func (f *FakeAPI) AuthorMetrics(ctx context.Context, authorID string) (AuthorMetrics, error) {
	id, err := NormalizeAuthorID(authorID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	if err := ctx.Err(); err != nil {
		return AuthorMetrics{}, err
	}
	if err := f.record("metrics:" + id); err != nil {
		return AuthorMetrics{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	metrics, ok := f.metrics[id]
	if !ok {
		return AuthorMetrics{}, NewStatusError(404, 0)
	}
	return metrics, nil
}

// WorkPages implements API.
func (f *FakeAPI) WorkPages(ctx context.Context, authorID string, start int) iter.Seq2[WorksPage, error] {
	return func(yield func(WorksPage, error) bool) {
		id, err := NormalizeAuthorID(authorID)
		if err != nil {
			yield(WorksPage{}, err)
			return
		}
		for start = max(0, start); ; {
			if err := ctx.Err(); err != nil {
				yield(WorksPage{}, err)
				return
			}
			if err := f.record("search:" + id + ":" + strconv.Itoa(start)); err != nil {
				yield(WorksPage{}, err)
				return
			}
			f.mu.Lock()
			all := f.works[id]
			end := min(len(all), start+f.pageSize)
			page := WorksPage{Start: start, NextStart: end, Total: len(all)}
			if start < end {
				page.Works = slices.Clone(all[start:end])
			} else {
				page.NextStart = start
			}
			page.Complete = page.NextStart >= len(all) || len(page.Works) == 0
			f.mu.Unlock()
			if !yield(page, nil) || page.Complete {
				return
			}
			start = page.NextStart
		}
	}
}

// Abstract implements API.
func (f *FakeAPI) Abstract(ctx context.Context, summary Work) (Work, error) {
	eid := strings.TrimSpace(summary.EID)
	if eid == "" {
		return Work{}, ErrInvalidEID
	}
	if err := ctx.Err(); err != nil {
		return Work{}, err
	}
	if err := f.record("abstract:" + eid); err != nil {
		return Work{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if work, ok := f.abstracts[eid]; ok {
		return work, nil
	}
	return summary, nil
}
