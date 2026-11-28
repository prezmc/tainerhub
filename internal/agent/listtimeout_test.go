package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// hangDocker's List never answers, like a wedged dockerd.
type hangDocker struct{ Docker }

func (hangDocker) List(ctx context.Context) ([]wire.Container, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A listing that never answers gives up, so snapshots and stats carry on.
func TestListContainersTimesOut(t *testing.T) {
	old := listTimeout
	listTimeout = 20 * time.Millisecond
	t.Cleanup(func() { listTimeout = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{a: &Agent{cfg: Config{Docker: hangDocker{}}}, ctx: ctx, cancel: cancel}
	done := make(chan error, 1)
	go func() { _, err := s.listContainers(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want a deadline error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listing still waiting on Docker")
	}
}
