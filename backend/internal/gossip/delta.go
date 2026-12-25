package gossip

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/hashicorp/memberlist"
)

// ErrDeferred requests a later replay without blocking subsequent pages.
var ErrDeferred = errors.New("delta contains deferred heads")

// Deltas optionally supplements State. ReadDelta returns an empty page at
// the head. Nonempty pages (up to 34 MiB) must advance next and tolerate
// repeated application. Methods may run concurrently with State and each other.
type Deltas interface {
	ReadDelta(ctx context.Context, after int64) (data []byte, next int64, err error)
	ApplyDelta(ctx context.Context, data []byte) error
}

// Implementations also accept both page formats in ApplyDelta.
type compactDeltas interface {
	ReadCompactDelta(ctx context.Context, after int64) ([]byte, int64, error)
}

const (
	deltaMagic = "\x00AFD1"
	maxPage    = 34 << 20
	// Memberlist caps encrypted streams at 20 MiB including framing.
	fragmentSize = 4 << 20
	pollInterval = 250 * time.Millisecond
	idleInterval = 10 * time.Second
)

// Legacy AFD1 peers ignore Batch on requests and always return raw pages.
var (
	extensions = [16]byte{'A', 'F', 'D', '1', 1}
	compact    = [16]byte{'A', 'F', 'D', '1', 2}
)

const (
	pull uint8 = iota
	idle
	wake
)

type session [len(deltaMagic) + 16]byte

// A zero size denotes a control frame. Each read gets a unique batch ID because
// concurrent updates can change page contents even for the same cursor.
type header struct {
	From, To    session
	After, Next int64
	Batch       [16]byte
	Size        uint32
	Index       uint8
}

type frame struct {
	header
	data []byte
}

func (h header) size() uint32 { return h.Size &^ compressed }

func (h header) encode(data []byte) []byte {
	n := binary.Size(h)
	buf := make([]byte, n+len(data))
	_, _ = binary.Encode(buf, binary.BigEndian, h)
	copy(buf[n:], data)
	return buf
}

type exchange struct {
	id session
	in chan frame
}

func newExchange() *exchange {
	x := &exchange{in: make(chan frame, 10)}
	copy(x.id[:], deltaMagic)
	rand.Read(x.id[len(deltaMagic):])
	return x
}

func (x *exchange) receive(buf []byte) {
	var h header
	n, err := binary.Decode(buf, binary.BigEndian, &h)
	if err != nil || h.To != x.id || h.After < 0 || h.size() > maxPage {
		return
	}
	data := buf[n:]
	if h.Size == 0 {
		if len(data) != 0 || h.Next != 0 || h.Index > wake || (h.Index != pull && h.Batch != extensions) {
			return
		}
	} else {
		left := int(h.size()) - int(h.Index)*fragmentSize
		if left <= 0 || len(data) != min(left, fragmentSize) || h.Next <= h.After {
			return
		}
	}
	select {
	case x.in <- frame{h, bytes.Clone(data)}:
	default:
	}
}

func (m *membership) targets() map[session]*memberlist.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.sessions)
}

func (m *membership) target(id session) *memberlist.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

type assembly struct {
	header
	data    []byte
	seen    uint16
	expires time.Time
}

type assemblies map[session]*assembly

// One bookmark per peer bounds memory even when an entire peer is ahead.
type deltaCursor struct {
	after, bookmark, highWater int64
	retry                      time.Time
}

func (c *deltaCursor) advance(next int64, err error, now time.Time) bool {
	if errors.Is(err, ErrDeferred) {
		if c.retry.IsZero() {
			c.bookmark, c.retry = c.after, now.Add(30*time.Second)
		}
	} else if err != nil {
		return false
	}
	if c.after < c.highWater && next >= c.highWater && !c.retry.IsZero() {
		c.retry = now.Add(30 * time.Second)
	}
	c.after = next
	return true
}

func (c *deltaCursor) replay(now time.Time) bool {
	if c.retry.IsZero() || now.Before(c.retry) || c.after < c.highWater {
		return false
	}
	c.highWater, c.after, c.retry = c.after, c.bookmark, time.Time{}
	return true
}

func (pending assemblies) collect(f frame) []byte {
	if f.size() <= fragmentSize {
		delete(pending, f.From)
		return f.data
	}
	a := pending[f.From]
	if a == nil {
		if len(pending) >= 2 {
			return nil
		}
		a = &assembly{header: f.header, data: make([]byte, f.size())}
		pending[f.From] = a
	}
	data := a.add(f)
	if data != nil {
		delete(pending, f.From)
	}
	return data
}

func (a *assembly) add(f frame) []byte {
	if f.Batch != a.Batch || f.Size != a.Size || f.Next != a.Next || a.seen&(1<<f.Index) != 0 {
		return nil
	}
	copy(a.data[int(f.Index)*fragmentSize:], f.data)
	a.seen |= 1 << f.Index
	a.expires = time.Now().Add(3 * time.Second)
	count := (len(a.data) + fragmentSize - 1) / fragmentSize
	if a.seen != (1<<count)-1 {
		return nil
	}
	return a.data
}

func (x *exchange) run(ctx context.Context, p *Peer, state Deltas) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var sends sync.WaitGroup
	defer sends.Wait()
	cursors := make(map[session]*deltaCursor)
	partial := make(assemblies)
	busy := make(map[session]bool)
	done := make(chan header, 2)
	// Sleep only after a head acknowledgement. The source checks locally
	// and repeats wake hints until a pull arrives; expiry repairs lost hints.
	sleeping := make(map[session]time.Time)
	watching := make(map[session]header)
	requests := make(chan struct{}, 8)
	capabilities := extensions
	if _, ok := state.(compactDeltas); ok {
		capabilities = compact
	}
	request := func(id session, node *memberlist.Node) {
		h := header{From: x.id, To: id, After: cursors[id].after, Batch: capabilities}
		select {
		case requests <- struct{}{}:
			sends.Go(func() {
				defer func() { <-requests }()
				_ = p.list.SendReliable(node, h.encode(nil))
			})
		default:
		}
	}
	respond := func(h header, node *memberlist.Node) {
		if busy[h.From] || len(busy) >= cap(done) {
			return
		}
		busy[h.From] = true
		sends.Go(func() {
			h.Index = x.respond(ctx, state, p.list, node, h)
			done <- h
		})
	}
	for {
		select {
		case <-ctx.Done():
			return
		case h := <-done:
			delete(busy, h.From)
			if h.Index == idle {
				watching[h.From] = h
			} else {
				delete(watching, h.From)
			}
		case now := <-ticker.C:
			nodes := p.nodes.targets()
			maps.DeleteFunc(cursors, func(id session, _ *deltaCursor) bool { return nodes[id] == nil })
			maps.DeleteFunc(sleeping, func(id session, until time.Time) bool {
				return nodes[id] == nil || !now.Before(until)
			})
			maps.DeleteFunc(watching, func(id session, _ header) bool { return nodes[id] == nil })
			maps.DeleteFunc(partial, func(id session, a *assembly) bool {
				return nodes[id] == nil || !now.Before(a.expires)
			})
			for id, node := range nodes {
				if cursors[id] == nil {
					cursors[id] = &deltaCursor{}
				}
				if partial[id] == nil && cursors[id].replay(now) {
					delete(sleeping, id)
				}
				if id != x.id && partial[id] == nil && sleeping[id].IsZero() {
					request(id, node)
				}
				if h, ok := watching[id]; ok {
					respond(h, node)
				}
			}
		case f := <-x.in:
			id := f.From
			node := p.nodes.target(id)
			if node == nil || id == x.id {
				continue
			}
			if f.Size == 0 && f.Index == pull {
				respond(f.header, node)
				continue
			}
			cursor := cursors[id]
			if cursor == nil || f.After != cursor.after {
				continue
			}
			if f.Size == 0 {
				if f.Index == idle {
					// Retention can remove the previous high water mark.
					cursor.highWater = cursor.after
					sleeping[id] = time.Now().Add(idleInterval)
				} else if !sleeping[id].IsZero() {
					delete(sleeping, id)
					request(id, node)
				}
				continue
			}
			delete(sleeping, id)
			data := partial.collect(f)
			if data != nil && f.Size&compressed != 0 {
				data = unpackPage(data)
			}
			if data != nil && cursor.advance(f.Next, state.ApplyDelta(ctx, data), time.Now()) {
				request(id, node)
			}
		}
	}
}

func (req header) read(ctx context.Context, state Deltas) ([]byte, int64, error) {
	if s, ok := state.(compactDeltas); ok && req.Batch == compact {
		return s.ReadCompactDelta(ctx, req.After)
	}
	return state.ReadDelta(ctx, req.After)
}

func (x *exchange) respond(ctx context.Context, state Deltas, list *memberlist.Memberlist, node *memberlist.Node, req header) uint8 {
	data, next, err := req.read(ctx, state)
	extended := req.Batch == extensions || req.Batch == compact
	if err != nil || len(data) > maxPage || (len(data) > 0 && next <= req.After) {
		return req.Index
	}
	if req.Index == idle && len(data) == 0 {
		return idle
	}
	if req.Index == idle || len(data) == 0 {
		if !extended {
			return pull
		}
		h := header{From: x.id, To: req.From, After: req.After, Batch: extensions, Index: idle}
		if req.Index == idle {
			h.Index = wake
		}
		_ = list.SendBestEffort(node, h.encode(nil))
		return idle
	}
	h := header{From: x.id, To: req.From, After: req.After, Next: next}
	if extended {
		var packed bool
		if data, packed = packPage(data); packed {
			h.Size = compressed
		}
	}
	h.Size |= uint32(len(data))
	rand.Read(h.Batch[:])
	for len(data) > 0 && ctx.Err() == nil {
		n := min(len(data), fragmentSize)
		if list.SendReliable(node, h.encode(data[:n])) != nil {
			return pull
		}
		h.Index++
		data = data[n:]
	}
	return pull
}
