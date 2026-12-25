package gossip

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/memberlist"
)

type deltaState struct {
	testState
	lock                sync.Mutex
	pages, applied      [][]byte
	reads               []int64
	failRead, failApply bool
}

func (s *deltaState) ReadDelta(_ context.Context, after int64) ([]byte, int64, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.reads = append(s.reads, after)
	if s.failRead {
		s.failRead = false
		return nil, after, errors.New("read failed")
	}
	if after >= int64(len(s.pages)) {
		return nil, after, nil
	}
	return s.pages[after], after + 1, nil
}

func (s *deltaState) ApplyDelta(_ context.Context, data []byte) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.failApply {
		s.failApply = false
		return errors.New("apply failed")
	}
	s.applied = append(s.applied, data)
	return nil
}

func (s *deltaState) has(pages ...[]byte) bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return slices.EqualFunc(s.applied, pages, bytes.Equal)
}

func (s *deltaState) read(after int64) bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return slices.Contains(s.reads, after)
}

type compactState struct{ deltaState }

func (s *compactState) ReadCompactDelta(_ context.Context, after int64) ([]byte, int64, error) {
	if after == 0 {
		return []byte("v2"), 1, nil
	}
	return nil, after, nil
}

func TestCompactNegotiation(t *testing.T) {
	t.Parallel()
	source := &compactState{deltaState{pages: [][]byte{[]byte("v1")}}}
	data, _, err := (header{}).read(t.Context(), source)
	if err != nil || string(data) != "v1" {
		t.Fatal("legacy request must use ReadDelta")
	}
	first := start(t, config("first"), source)
	addr := first.Addresses()["first"]
	regular, modern := &deltaState{}, &compactState{}
	start(t, config("regular", addr), regular)
	start(t, config("modern", addr), modern)
	await(t, 3*time.Second, func() bool {
		return regular.has([]byte("v1")) && modern.has([]byte("v2"))
	})
}

func TestDeferredCursor(t *testing.T) {
	now := time.Unix(1800000000, 0)
	c := deltaCursor{after: 3}
	if !c.advance(7, ErrDeferred, now) || !c.advance(9, nil, now) || c.replay(now) || c.after != 9 {
		t.Fatal("deferred page blocked subsequent pages")
	}
	now = now.Add(30 * time.Second)
	if !c.replay(now) || c.after != 3 || c.advance(7, errors.New("invalid"), now) || c.after != 3 {
		t.Fatal("lost replay position")
	}
	if !c.advance(7, ErrDeferred, now) || c.replay(now.Add(time.Minute)) {
		t.Fatal("slow replay must reach the previous high water mark")
	}
	now = now.Add(time.Minute)
	if !c.advance(10, nil, now) || c.replay(now) || !c.replay(now.Add(time.Minute)) || c.after != 3 {
		t.Fatal("missing or immediate second replay")
	}
	if !c.advance(10, nil, now) || c.replay(now.Add(time.Hour)) {
		t.Fatal("replayed a fully applied page")
	}
}

func TestDeltaPull(t *testing.T) {
	t.Parallel()
	a := &deltaState{failRead: true}
	for i := range 16 {
		a.pages = append(a.pages, []byte{byte(i)})
	}
	b := &deltaState{failApply: true, pages: [][]byte{[]byte("reverse")}}
	a.set([]byte("silence"))
	first := start(t, config("first"), a)
	second := start(t, config("second", first.Addresses()["first"]), b)
	await(t, 3*time.Second, func() bool {
		return a.read(16) && b.has(a.pages...) && a.has(b.pages...) && b.received([]byte("silence"))
	})
	b.set(bytes.Repeat([]byte("receipt"), 4096))
	await(t, 2*time.Second, func() bool { return a.received(b.local) })
	legacy := start(t, config("legacy", second.Addresses()["second"]), &testState{local: []byte("legacy")})
	await(t, 2*time.Second, func() bool { return b.received([]byte("legacy")) && len(legacy.Members()) == 3 })
}

func TestDeltaPartitionAndRestart(t *testing.T) {
	t.Parallel()
	old, missed, fresh := []byte("old"), []byte("missed"), []byte("fresh")
	a := &deltaState{pages: [][]byte{old}}
	b := &deltaState{}
	first := start(t, config("first"), a)
	addr := first.Addresses()["first"]
	second := start(t, config("second", addr), b)
	await(t, 2*time.Second, func() bool { return b.has(old) && a.read(1) })

	// Blackhole the return path while requests still reach the source.
	sink, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sink.Close() }()
	var id session
	var target *memberlist.Node
	for sid, node := range first.nodes.targets() {
		if node.Name == "second" {
			id, target = sid, node
		}
	}
	if target == nil {
		t.Fatal("missing peer")
	}
	redirect := func(n *memberlist.Node) {
		first.nodes.mu.Lock()
		defer first.nodes.mu.Unlock()
		first.nodes.sessions[id] = n
	}
	redirect(&memberlist.Node{Name: target.Name, Addr: target.Addr, Port: uint16(sink.Addr().(*net.TCPAddr).Port)})
	a.lock.Lock()
	a.pages = append(a.pages, missed)
	a.reads = nil
	a.lock.Unlock()
	await(t, 2*time.Second, func() bool {
		a.lock.Lock()
		defer a.lock.Unlock()
		return len(a.reads) >= 3 && a.reads[2] == 1
	})
	if !b.has(old) {
		t.Fatal("advanced during partition")
	}
	redirect(target)
	await(t, 2*time.Second, func() bool { return b.has(old, missed) && a.read(2) })
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	c := config("first", second.Addresses()["second"])
	c.Bind, c.Advertise = addr, addr
	restarted := &deltaState{pages: [][]byte{fresh}}
	start(t, c, restarted)
	await(t, 8*time.Second, func() bool { return restarted.read(0) && b.has(old, missed, fresh) })
}

func TestDeltaMaximumPage(t *testing.T) {
	page := make([]byte, 34<<20)
	rand.Read(page)
	a := &deltaState{pages: [][]byte{page}}
	b := &deltaState{}
	t.Cleanup(func() {
		if t.Failed() {
			a.lock.Lock()
			t.Logf("source cursors: %v", a.reads)
			a.lock.Unlock()
			b.lock.Lock()
			t.Logf("pages applied: %d", len(b.applied))
			b.lock.Unlock()
		}
	})
	first := start(t, config("first"), a)
	start(t, config("second", first.Addresses()["first"]), b)
	// Allow for race instrumentation on shared runners processing incompressible data.
	await(t, 2*time.Minute, func() bool { return a.read(1) && b.has(page) })
}

func TestPageCompression(t *testing.T) {
	raw := bytes.Repeat([]byte("alert heartbeat"), 1<<16)
	data, ok := packPage(raw)
	if !ok || len(data) >= len(raw)/10 || !bytes.Equal(unpackPage(data), raw) {
		t.Fatal("expected a smaller, lossless page")
	}
	if unpackPage(data[:len(data)-1]) != nil || unpackPage(append(bytes.Clone(data), 0)) != nil {
		t.Fatal("accepted truncated or trailing data")
	}
	for _, size := range []uint32{0, 1, uint32(len(raw) + 1), maxPage + 1} {
		binary.BigEndian.PutUint32(data, size)
		if unpackPage(data) != nil {
			t.Fatalf("accepted incorrect size %d", size)
		}
	}
}

func TestIdleWake(t *testing.T) {
	t.Parallel()
	a, b := &deltaState{}, &deltaState{}
	first := start(t, config("first"), a)
	second := start(t, config("second", first.Addresses()["first"]), b)
	await(t, 2*time.Second, func() bool { return a.read(0) && b.read(0) })
	// A TCP sink counts pulls while UDP notifications still reach the peer.
	sink, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sink.Close() }()
	time.Sleep(2 * pollInterval)
	for id, node := range second.nodes.targets() {
		if node.Name != "first" {
			continue
		}
		second.nodes.mu.Lock()
		second.nodes.sessions[id] = &memberlist.Node{Name: node.Name, Addr: node.Addr, Port: uint16(sink.Addr().(*net.TCPAddr).Port)}
		second.nodes.mu.Unlock()
		if err := sink.SetDeadline(time.Now().Add(4 * pollInterval)); err != nil {
			t.Fatal(err)
		}
		if conn, err := sink.Accept(); err == nil {
			_ = conn.Close()
			t.Fatal("unexpected idle pull")
		} else if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		second.nodes.mu.Lock()
		second.nodes.sessions[id] = node
		second.nodes.mu.Unlock()
	}
	page := bytes.Repeat([]byte("heartbeat"), 10000)
	a.lock.Lock()
	a.pages = [][]byte{page}
	a.lock.Unlock()
	await(t, 2*time.Second, func() bool { return b.has(page) })
}

func TestDeltaMissingFragment(t *testing.T) {
	t.Parallel()
	a, b := &deltaState{}, &deltaState{}
	first := start(t, config("first"), a)
	second := start(t, config("second", first.Addresses()["first"]), b)
	await(t, 2*time.Second, func() bool { return a.read(0) && b.read(0) })
	var h header
	var target *memberlist.Node
	for sid, node := range first.nodes.targets() {
		if node.Name == "first" {
			h.From = sid
		} else {
			h.To, target = sid, node
		}
	}
	// Deliver only the tail, then publish a different page at the same cursor.
	h.Size, h.Index, h.Next = fragmentSize+1, 1, 1
	if err := first.list.SendReliable(target, h.encode([]byte{9})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	page := bytes.Repeat([]byte{1}, fragmentSize+1)
	a.lock.Lock()
	a.pages = [][]byte{page}
	a.lock.Unlock()
	await(t, 8*time.Second, func() bool { return a.read(1) && b.has(page) })
	if len(second.Members()) != 2 {
		t.Fatal("lost membership during repair")
	}
}

func TestDeltaFragments(t *testing.T) {
	x, y := newExchange(), newExchange()
	d := &delegate{delta: x, incoming: make(chan []byte, 1)}
	h := header{From: y.id, To: x.id, Next: 1, Size: fragmentSize + 1, Index: 1}
	buf := h.encode([]byte{7})
	d.NotifyMsg(buf)
	buf[len(buf)-1] = 9
	pending := make(assemblies)
	if pending.collect(<-x.in) != nil {
		t.Fatal("applied incomplete page")
	}
	h.Index = 0
	h.Batch[0]++
	d.NotifyMsg(h.encode(make([]byte, fragmentSize)))
	if pending.collect(<-x.in) != nil {
		t.Fatal("mixed batches")
	}
	h.Batch[0]--
	d.NotifyMsg(h.encode(make([]byte, fragmentSize)))
	if got := pending.collect(<-x.in); len(got) != fragmentSize+1 || got[fragmentSize] != 7 {
		t.Fatal("incorrect out-of-order assembly or retained borrowed buffer")
	}
	d.NotifyMsg(buf[:len(buf)-1])
	h.Size = maxPage + 1
	d.NotifyMsg(h.encode(make([]byte, fragmentSize)))
	h.Size, h.Index = 1, 255
	d.NotifyMsg(h.encode([]byte{1}))
	h.Index, h.Next = 0, 0
	d.NotifyMsg(h.encode([]byte{1}))
	h.Next, h.To = 1, y.id
	d.NotifyMsg(h.encode([]byte{1}))
	if len(x.in) != 0 || len(d.incoming) != 0 {
		t.Fatal("accepted invalid delta or passed it to snapshot merge")
	}
}
