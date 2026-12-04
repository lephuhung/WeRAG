package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

func completeStream() *stubStreamManager {
	return &stubStreamManager{events: []interfaces.StreamEvent{
		{ID: "answer-1", Type: types.ResponseTypeAnswer, Content: "xong"},
		{ID: "complete-1", Type: "complete", Done: true},
	}}
}

// Clients send the next message as soon as they read the complete event, so
// it must not go out while the turn still holds the session's live-run lock
// (that next message got HTTP 409 "another turn is already running").
func TestHandleAgentEventsForSSE_CompleteWaitsForTurnDone(t *testing.T) {
	h := &Handler{streamManager: completeStream()}
	c, recorder := newTestGinContext(t, "")

	done := make(chan struct{})
	var released atomic.Bool
	go func() {
		time.Sleep(400 * time.Millisecond) // well past the 100 ms poll tick
		released.Store(true)
		close(done)
	}()

	h.handleAgentEventsForSSE(context.Background(), c, "sess1", "msg1", "req-1", nil, false, nil, done)

	assert.True(t, released.Load(), "complete went out before the turn released the session")
	assert.Contains(t, recorder.Body.String(), `"response_type":"complete"`)
}

// A turn that never finishes its cleanup must not hang the client.
func TestHandleAgentEventsForSSE_CompleteSentAfterWaitRunsOut(t *testing.T) {
	old := turnDoneWait
	turnDoneWait = 50 * time.Millisecond
	t.Cleanup(func() { turnDoneWait = old })

	h := &Handler{streamManager: completeStream()}
	c, recorder := newTestGinContext(t, "")

	start := time.Now()
	h.handleAgentEventsForSSE(context.Background(), c, "sess1", "msg1", "req-1", nil, false, nil, make(chan struct{}))

	assert.Less(t, time.Since(start), 2*time.Second)
	assert.Contains(t, recorder.Body.String(), `"response_type":"complete"`)
}

// A user stop also waits (briefly) for the cancelled turn to release the session.
func TestHandleAgentEventsForSSE_StopWaitsForTurnDone(t *testing.T) {
	h := &Handler{streamManager: &stubStreamManager{events: []interfaces.StreamEvent{
		{ID: "stop-1", Type: types.ResponseType(event.EventStop), Done: true},
	}}}
	c, recorder := newTestGinContext(t, "")

	done := make(chan struct{})
	var released atomic.Bool
	go func() {
		time.Sleep(400 * time.Millisecond)
		released.Store(true)
		close(done)
	}()

	h.handleAgentEventsForSSE(context.Background(), c, "sess1", "msg1", "req-1", nil, false, nil, done)

	assert.True(t, released.Load(), "stop went out before the turn released the session")
	assert.Contains(t, recorder.Body.String(), `"response_type":"stop"`)
}

func TestWaitForTurnDone(t *testing.T) {
	assert.True(t, waitForTurnDone(context.Background(), nil, time.Millisecond), "nil channel: nothing to wait for")

	closed := make(chan struct{})
	close(closed)
	assert.True(t, waitForTurnDone(context.Background(), closed, time.Second))

	assert.False(t, waitForTurnDone(context.Background(), make(chan struct{}), 10*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.True(t, waitForTurnDone(ctx, make(chan struct{}), time.Second), "a gone client stops the wait")
}
