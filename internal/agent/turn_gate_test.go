package agent

import (
	"context"
	"testing"
	"time"
)

func TestAgentTurnGateSerializesAndHonorsCancellation(t *testing.T) {
	a := &Agent{}
	if !a.acquireTurn(context.Background()) {
		t.Fatal("first turn did not acquire gate")
	}

	acquired := make(chan bool, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	go func() { acquired <- a.acquireTurn(ctx) }()
	if got := <-acquired; got {
		t.Fatal("second turn acquired while first turn was active")
	}

	a.releaseTurn()
	if !a.acquireTurn(context.Background()) {
		t.Fatal("gate was not reusable after release")
	}
	a.releaseTurn()
}

func TestAgentTurnGateQueuesUntilRelease(t *testing.T) {
	a := &Agent{}
	if !a.acquireTurn(context.Background()) {
		t.Fatal("first turn did not acquire gate")
	}

	acquired := make(chan struct{})
	go func() {
		if a.acquireTurn(context.Background()) {
			close(acquired)
		}
	}()
	select {
	case <-acquired:
		t.Fatal("queued turn acquired before release")
	case <-time.After(20 * time.Millisecond):
	}

	a.releaseTurn()
	select {
	case <-acquired:
		a.releaseTurn()
	case <-time.After(time.Second):
		t.Fatal("queued turn did not acquire after release")
	}
}
