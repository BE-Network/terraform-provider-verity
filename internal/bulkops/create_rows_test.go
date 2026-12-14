package bulkops

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTimedOutCreateReportsWhetherTheObjectExists(t *testing.T) {
	t.Parallel()
	for name, created := range map[string]bool{"during the PUT": false, "while setting the rows": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := NewManager(nil, nil, nil, "datacenter")
			ctx := context.Background()
			id := m.AddPut(ctx, "ipv6_prefix_list", "rows", createWithRows{})
			m.markOperationsAsExecuting("ipv6_prefix_list", "PUT", []string{"rows"})
			if created {
				m.markAwaitingRows("ipv6_prefix_list", []string{"rows"})
			}
			err := m.WaitForOperation(ctx, id, time.Nanosecond)
			if err == nil {
				t.Fatal("the wait didn't time out")
			}
			var rowsErr *createRowsError
			if got := errors.As(err, &rowsErr); got != created {
				t.Fatalf("reports an existing object = %v, want %v: %v", got, created, err)
			}
		})
	}
}

func TestRecordedOutcomeWinsOverGivingUp(t *testing.T) {
	t.Parallel()
	rejected := errors.New("rejected")
	for name, outcome := range map[string]error{"success": nil, "failure": rejected} {
		for _, reason := range []string{"cancelled", "timed out"} {
			t.Run(name+" then "+reason, func(t *testing.T) {
				t.Parallel()
				m := NewManager(nil, nil, nil, "datacenter")
				id := m.AddPut(context.Background(), "ipv6_prefix_list", "rows", createWithRows{})
				m.markOperationsAsExecuting("ipv6_prefix_list", "PUT", []string{"rows"})
				m.markAwaitingRows("ipv6_prefix_list", []string{"rows"})

				m.operationMutex.Lock()
				m.operationResults[id] = outcome == nil
				if outcome != nil {
					m.operationErrors[id] = outcome
				}
				m.operationMutex.Unlock()

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				timeout := time.Nanosecond
				if reason == "cancelled" {
					cancel()
					timeout = time.Hour
				}
				if err := m.WaitForOperation(ctx, id, timeout); err != outcome {
					t.Fatalf("wait returned %v, want the recorded outcome %v", err, outcome)
				}
				if m.pendingOperations[id].Abandoned {
					t.Fatal("a settled operation was marked as abandoned")
				}
			})
		}
	}
}

func TestGivingUpWhileTheObjectIsCreated(t *testing.T) {
	t.Parallel()
	for i := 0; i < 20; i++ {
		m := NewManager(nil, nil, nil, "datacenter")
		id := m.AddPut(context.Background(), "ipv6_prefix_list", "rows", createWithRows{})
		m.markOperationsAsExecuting("ipv6_prefix_list", "PUT", []string{"rows"})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			m.markAwaitingRows("ipv6_prefix_list", []string{"rows"})
		}()
		go cancel()
		if m.WaitForOperation(ctx, id, time.Nanosecond) == nil {
			t.Fatal("the wait succeeded without an outcome")
		}
		<-done
	}
}
