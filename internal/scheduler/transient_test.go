package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestPermanentFireErrorStillRetiresOneShot is ported from upstream
// charmbracelet/crush#3466 (internal/scheduler/transient_test.go). The
// fork has no TransientError, so every fire error is a real failure: a
// one-shot that fails must be retired by the tick rather than left due,
// where it would fire again on every following tick.
func TestPermanentFireErrorStillRetiresOneShot(t *testing.T) {
	t.Parallel()

	store := NewStore("")
	clock := &fixedClock{t: time.Date(2026, 10, 2, 10, 30, 0, 0, time.Local)}
	store.now = clock.now

	recurring := false
	_, err := store.Create("s1", "45 10 * * *", "one-shot", recurring, false)
	require.NoError(t, err)

	s := NewScheduler(store, func(_ context.Context, _ Task) error {
		return errors.New("real failure")
	})

	clock.t = clock.t.Add(16 * time.Minute)
	s.Tick(t.Context())
	require.Empty(t, store.List("s1"), "a real failure retires a one-shot task")
	require.Empty(t, store.ListAll())
}

// fixedClock is a mutable clock for driving tasks due.
type fixedClock struct{ t time.Time }

func (c *fixedClock) now() time.Time { return c.t }
