// Package backoff retries an action a bounded number of times, doubling the
// wait between attempts. It runs on github.com/cenkalti/backoff/v5 with fixed
// waits (no jitter or cap) and no time limit, so only max bounds the retries.
package backoff

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	cenkalti "github.com/cenkalti/backoff/v5"
)

// Exponential calls action up to max times, waiting wait before the second
// attempt and doubling the wait after each further failure. It stops early
// when action succeeds or reports retry false, and returns the last error.
func Exponential(action func() (err error, retry bool), max uint, wait time.Duration) error {
	return ExponentialWithContext(context.Background(), action, max, wait)
}

// ExponentialWithContext is like Exponential but stops waiting once ctx is
// done. The error then wraps both ctx.Err() and the action's last error, so
// callers can detect the cancellation (e.g. an http.Client.Timeout) and see
// what failed.
func ExponentialWithContext(ctx context.Context, action func() (err error, retry bool), max uint, wait time.Duration) error {
	if max == 0 {
		return nil
	}

	var lastErr error
	_, err := cenkalti.Retry(ctx, func() (struct{}, error) {
		err, retry := action()
		lastErr = err
		if err != nil && !retry {
			return struct{}{}, cenkalti.Permanent(err)
		}
		return struct{}{}, err
	},
		cenkalti.WithBackOff(&cenkalti.ExponentialBackOff{
			InitialInterval: wait,
			Multiplier:      2,
			MaxInterval:     math.MaxInt64,
		}),
		cenkalti.WithMaxTries(max),
		cenkalti.WithMaxElapsedTime(0),
	)
	if err != nil && ctx.Err() != nil && lastErr != nil && !errors.Is(err, lastErr) {
		return fmt.Errorf("%w: %w", ctx.Err(), lastErr)
	}
	return err
}
