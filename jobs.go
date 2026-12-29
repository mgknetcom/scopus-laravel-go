package scopus

import (
	"context"
	"errors"
	"strconv"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/queue"
	"go.laravel.com/rate"
)

// rateLimitKey is shared by both jobs and every worker.
const rateLimitKey = "scopus-laravel"

// SyncProfileJob synchronizes the metrics of one profile on a queue worker.
// Dispatch it with Scopus.QueueProfileSync, which applies the configured
// connection, queue and retry window.
type SyncProfileJob struct {
	ProfileID int64
	// RetryForMinutes is the retry window. Zero uses 360 minutes.
	RetryForMinutes int `json:",omitempty"`
}

// JobName keeps the job name stable across refactors.
func (SyncProfileJob) JobName() string { return "scopus.sync-profile" }

// JobOptions makes the job unique per profile for an hour and retries it
// within RetryFor, failing after three errors.
func (j SyncProfileJob) JobOptions() queue.Options {
	return profileJobOptions(j.RetryForMinutes, time.Minute)
}

// UniqueID is the profile ID.
func (j SyncProfileJob) UniqueID() string { return strconv.FormatInt(j.ProfileID, 10) }

// Middleware applies the shared Scopus rate limit and prevents overlapping
// runs for the same profile.
func (j SyncProfileJob) Middleware() []queue.Middleware {
	return profileJobMiddleware("scopus-profile", j.ProfileID)
}

// Handle synchronizes the profile.
func (j SyncProfileJob) Handle(ctx context.Context) error {
	_, err := From(ctx).SyncProfile(ctx, j.ProfileID)
	return jobOutcome(err)
}

// DiscoverWorksJob discovers the works of one profile on a queue worker.
// Dispatch it with Scopus.QueueDiscovery.
type DiscoverWorksJob struct {
	ProfileID int64
	// RetryForMinutes is the retry window. Zero uses 360 minutes.
	RetryForMinutes int `json:",omitempty"`
}

// JobName keeps the job name stable across refactors.
func (DiscoverWorksJob) JobName() string { return "scopus.discover-works" }

// JobOptions is like SyncProfileJob's, with a 15 minute attempt timeout.
func (j DiscoverWorksJob) JobOptions() queue.Options {
	return profileJobOptions(j.RetryForMinutes, 15*time.Minute)
}

// UniqueID is the profile ID.
func (j DiscoverWorksJob) UniqueID() string { return strconv.FormatInt(j.ProfileID, 10) }

// Middleware is like SyncProfileJob's.
func (j DiscoverWorksJob) Middleware() []queue.Middleware {
	return profileJobMiddleware("scopus-discovery", j.ProfileID)
}

// Handle runs the discovery.
func (j DiscoverWorksJob) Handle(ctx context.Context) error {
	_, err := From(ctx).Discover(ctx, j.ProfileID)
	return jobOutcome(err)
}

// profileJobOptions bounds attempts by time and by errors rather than by a
// fixed number of tries, because rate-limit releases would use them up.
func profileJobOptions(retryForMinutes int, timeout time.Duration) queue.Options {
	retryFor := time.Duration(retryForMinutes) * time.Minute
	if retryFor <= 0 {
		retryFor = 6 * time.Hour
	}
	return queue.Options{
		UniqueFor: time.Hour,
		RetryFor:  retryFor,
		MaxErrors: 3,
		Backoff:   []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute},
		Timeout:   timeout,
	}
}

func profileJobMiddleware(overlapKey string, profileID int64) []queue.Middleware {
	return []queue.Middleware{
		func(ctx context.Context, next func(context.Context) error) error {
			if _, err := rate.Attempt(ctx, rateLimitKey, rate.PerMinute(From(ctx).cfg.RequestsPerMinute)); err != nil {
				return err
			}
			return next(ctx)
		},
		func(ctx context.Context, next func(context.Context) error) error {
			lock := cache.Lock(overlapKey+"-"+strconv.FormatInt(profileID, 10), time.Hour)
			acquired, err := lock.Acquire(ctx)
			if err != nil {
				return err
			}
			if !acquired {
				return queue.Release(time.Minute)
			}
			defer func() { _, _ = lock.Release(context.WithoutCancel(ctx)) }()
			return next(ctx)
		},
	}
}

// jobOutcome maps an error to the queue lifecycle: a profile that no longer
// exists ends the job, a 429 with a known delay releases it for that delay,
// errors a retry cannot fix (rejected credentials, a missing record, a
// missing API key) fail it at once, and anything else is retried.
func jobOutcome(err error) error {
	if err == nil || errors.Is(err, ErrProfileNotFound) {
		return nil
	}
	var apiErr *APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.Retryable && apiErr.HasRetryAfter:
		return queue.Release(apiErr.RetryAfter)
	case errors.Is(err, ErrConfiguration):
		return queue.Fail(err)
	case errors.As(err, &apiErr) && !apiErr.Retryable &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded):
		return queue.Fail(err)
	}
	return err
}

// QueueProfileSync dispatches a SyncProfileJob on the configured connection
// and queue.
func (s *Scopus) QueueProfileSync(ctx context.Context, profileID int64) (queue.JobID, error) {
	return s.pending().Dispatch(ctx, SyncProfileJob{ProfileID: profileID, RetryForMinutes: int(s.cfg.RetryFor / time.Minute)})
}

// QueueDiscovery dispatches a DiscoverWorksJob on the configured connection
// and queue.
func (s *Scopus) QueueDiscovery(ctx context.Context, profileID int64) (queue.JobID, error) {
	return s.pending().Dispatch(ctx, DiscoverWorksJob{ProfileID: profileID, RetryForMinutes: int(s.cfg.RetryFor / time.Minute)})
}

func (s *Scopus) pending() *queue.PendingDispatch {
	dispatch := queue.OnQueue(s.cfg.Queue)
	if s.cfg.QueueConnection != "" {
		dispatch = dispatch.OnConnection(s.cfg.QueueConnection)
	}
	return dispatch
}
