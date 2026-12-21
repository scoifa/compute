package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/store"
)

func watchJob(ctx context.Context, c *api.Client, endpoint, id string, interval time.Duration, out io.Writer) error {
	encoder := json.NewEncoder(out)
	failures := 0
	var previous store.Job
	havePrevious := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var job store.Job
		err := c.Call(ctx, "GET", endpoint, nil, &job)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failures++
			var response *api.HTTPError
			var transport net.Error
			retryable := errors.As(err, &transport)
			if errors.As(err, &response) {
				retryable = response.Status == 429 || response.Status >= 500
			}
			if !retryable || failures >= 3 {
				return fmt.Errorf("watch stopped: %w", err)
			}
			if err := encoder.Encode(struct {
				Event       string `json:"event"`
				RetryMillis int64  `json:"retry_in_ms"`
			}{"unavailable", interval.Milliseconds()}); err != nil {
				return err
			}
		} else {
			if job.ID != id || job.Tiles < 1 || job.Done < 0 || job.Done > job.Tiles {
				return fmt.Errorf("invalid job progress response")
			}
			switch job.State {
			case "active", "cancelled", "failed":
			case "completed":
				if job.Done != job.Tiles {
					return fmt.Errorf("incomplete terminal job response")
				}
			default:
				return fmt.Errorf("unknown job state")
			}
			// Recovery re-emits the current observation even if progress has not changed.
			if !havePrevious || failures > 0 || job != previous {
				if err := encoder.Encode(struct {
					Event string    `json:"event"`
					Job   store.Job `json:"job"`
				}{"progress", job}); err != nil {
					return err
				}
			}
			previous, havePrevious, failures = job, true, 0
			switch job.State {
			case "completed":
				return nil
			case "cancelled", "failed":
				return fmt.Errorf("job %s", job.State)
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
