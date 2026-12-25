package storage

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestWorkerSessionLoss(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		if cfg.PostgresDSN == "" {
			t.Skip("requires PostgreSQL")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		if err := Migrate(ctx, cfg); err != nil {
			cancel()
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		defer func() { cancel(); wg.Wait() }()
		start := func() (*Store, <-chan context.Context) {
			s, err := Open(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			terms := make(chan context.Context, 1)
			wg.Go(func() {
				s.contend(ctx, func(term context.Context) {
					terms <- term
					<-term.Done()
				})
				close(terms)
			})
			return s, terms
		}
		first, terms := start()
		term := <-terms
		if term == nil || first.SaveGatewayCheckpoint(term, []byte(`{}`)) != nil {
			t.Fatal("first worker did not acquire leadership")
		}
		second, other := start()
		if <-other != nil {
			t.Fatal("two workers acquired leadership")
		}
		var killed bool
		if err := second.state.QueryRowContext(ctx, "SELECT pg_terminate_backend($1, 2000)", term.Value(leaderKey{})).Scan(&killed); err != nil || !killed {
			t.Fatal("cannot drop leader connection", err)
		}
		next, replacement := start()
		active := <-replacement
		if active == nil || next.SaveGatewayCheckpoint(active, []byte(`{"version":1}`)) != nil {
			t.Fatal("replacement did not take over")
		}
		if first.SaveGatewayCheckpoint(context.WithoutCancel(term), []byte(`{}`)) == nil {
			t.Fatal("former leader overwrote replacement checkpoint")
		}
		select {
		case <-term.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("former leader did not stop")
		}
	})
}
