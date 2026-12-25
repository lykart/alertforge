package gossip

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"
)

type testState struct {
	mu            sync.Mutex
	local, remote []byte
	drop          bool
}

func (s *testState) set(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.local = data
}

func (s *testState) Snapshot(context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.local, nil
}

func (s *testState) Merge(_ context.Context, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.drop {
		s.remote = data
	}
	return nil
}

func (s *testState) received(data []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Equal(s.remote, data)
}

func config(name string, peers ...string) Config {
	return Config{Name: name, Bind: "127.0.0.1:0", Cluster: "test", Key: bytes.Repeat([]byte{1}, 32), Peers: peers}
}

func start(t *testing.T, c Config, s State) *Peer {
	t.Helper()
	p, err := Start(context.Background(), c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return p
}

func await(t *testing.T, timeout time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for gossip")
}

func TestPeers(t *testing.T) {
	a, b := &testState{}, &testState{}
	first := start(t, config("z"), a)
	addr := first.Addresses()["z"]
	second := start(t, config("a", addr), b)
	want := map[string]string{"z": addr, "a": second.Addresses()["a"]}
	await(t, 2*time.Second, func() bool {
		return maps.Equal(first.Addresses(), want) && maps.Equal(second.Addresses(), want) &&
			slices.Equal(first.Members(), []string{"a", "z"})
	})
	small := []byte("silence")
	a.set(small)
	await(t, time.Second, func() bool { return b.received(small) })
	large := bytes.Repeat([]byte("abcd"), 64<<10)
	b.set(large)
	await(t, time.Second, func() bool { return a.received(large) })
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	await(t, time.Second, func() bool { return slices.Equal(first.Members(), []string{"z"}) })
}

func TestRepair(t *testing.T) {
	t.Parallel()
	data := []byte("repair")
	seed := start(t, config("seed"), &testState{local: data})
	addr := seed.Addresses()["seed"]
	state := &testState{drop: true}
	peer := start(t, config("peer"), state)
	if _, err := peer.list.Join([]string{addr}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	state.mu.Lock()
	state.drop = false
	state.mu.Unlock()
	await(t, 7*time.Second, func() bool { return state.received(data) })
}

func TestRejoin(t *testing.T) {
	t.Parallel()
	seed := start(t, config("seed"), &testState{})
	addr := seed.Addresses()["seed"]
	state := &testState{}
	peer := start(t, config("peer", addr), state)
	await(t, time.Second, func() bool { return len(peer.Members()) == 2 })
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	await(t, time.Second, func() bool { return len(peer.Members()) == 1 })
	c := config("seed")
	c.Bind, c.Advertise = addr, addr
	restarted := start(t, c, &testState{local: []byte("new")})
	await(t, 8*time.Second, func() bool {
		return len(peer.Members()) == 2 && len(restarted.Members()) == 2 && state.received([]byte("new"))
	})
}

func TestIsolation(t *testing.T) {
	state := &testState{}
	p := start(t, config("local"), state)
	for _, field := range []string{"key", "label"} {
		c := config(field)
		if field == "key" {
			c.Key[0]++
		} else {
			c.Cluster = "other"
		}
		other := start(t, c, &testState{local: []byte("other")})
		if n, err := other.list.Join([]string{p.Addresses()["local"]}); n != 0 || err == nil {
			t.Fatalf("unexpected join with different %s", field)
		}
	}
	if len(p.Members()) != 1 || !state.received(nil) {
		t.Fatal("isolated cluster accepted peer or data")
	}
}

func TestDelegateBounds(t *testing.T) {
	d := &delegate{incoming: make(chan []byte, 1), changed: make(chan struct{}, 1)}
	state := &testState{local: []byte("small")}
	d.refresh(t.Context(), state)
	if d.GetBroadcasts(1, 5) != nil {
		t.Fatal("ignored overhead")
	}
	for range 3 {
		if len(d.GetBroadcasts(1, 6)) != 1 {
			t.Fatal("missing broadcast")
		}
	}
	d.refresh(t.Context(), state)
	if d.GetBroadcasts(1, 6) != nil {
		t.Fatal("rebroadcast unchanged snapshot")
	}
	data := make([]byte, maxState+1)
	state.set(data[:maxState])
	d.refresh(t.Context(), state)
	if len(d.LocalState(false)) != maxState || d.GetBroadcasts(0, maxState) != nil {
		t.Fatal("large snapshot must only use TCP")
	}
	state.set(data)
	d.refresh(t.Context(), state)
	d.MergeRemoteState(data, true)
	if d.LocalState(false) != nil || len(d.incoming) != 0 {
		t.Fatal("accepted oversized snapshot")
	}
	msg := []byte("one")
	d.NotifyMsg(msg)
	msg[0] = 'x'
	d.NotifyMsg([]byte("two"))
	if string(<-d.incoming) != "one" {
		t.Fatal("retained borrowed buffer or replaced queued message")
	}
}
