package checkrun

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

func TestParserLifetimeCancelsAndWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cleaned := make(chan struct{})
		scan, stop := withParserLifetime(func(ctx context.Context, request plan.PolyglotRequest) (plan.PolyglotResult, error) {
			select {
			case <-ctx.Done():
				time.Sleep(time.Millisecond)
				close(cleaned)
			case <-time.After(5 * time.Second):
				t.Error("parser never received cancellation")
			}
			return plan.PolyglotResult{}, ctx.Err()
		})
		go scan(plan.PolyglotRequest{})
		synctest.Wait()
		stop()
		select {
		case <-cleaned:
		default:
			t.Fatal("check returned before parser cleanup")
		}
		if _, err := scan(plan.PolyglotRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("parser started after cancellation: %v", err)
		}
	})
}

func TestParserLifetimeBoundsWaitForStalledCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		scan, stop := withParserLifetime(func(ctx context.Context, request plan.PolyglotRequest) (plan.PolyglotResult, error) {
			<-release
			return plan.PolyglotResult{}, nil
		})
		go scan(plan.PolyglotRequest{})
		synctest.Wait()
		start := time.Now()
		stop()
		if waited := time.Since(start); waited != time.Second {
			t.Fatalf("cleanup waited %v, want one second", waited)
		}
	})
}
