package gossip

import (
	"bytes"
	"context"
	"sync"
	"time"
)

const (
	maxState     = 8 << 20
	maxBroadcast = 1024
)

type delegate struct {
	delta     *exchange
	incoming  chan []byte
	changed   chan struct{}
	mu        sync.Mutex
	snapshot  []byte
	remaining int
}

func (d *delegate) run(ctx context.Context, state State) {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	d.refresh(ctx, state)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.refresh(ctx, state)
		case data := <-d.incoming:
			_ = state.Merge(ctx, data)
		}
	}
}

func (d *delegate) refresh(ctx context.Context, state State) {
	data, err := state.Snapshot(ctx)
	if err != nil {
		return
	}
	if len(data) > maxState {
		data = nil
	}
	if bytes.Equal(data, d.LocalState(false)) {
		return
	}
	snapshot := bytes.Clone(data)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.snapshot = snapshot
	d.remaining = 0
	if len(snapshot) > 0 && len(snapshot) <= maxBroadcast {
		d.remaining = 3
	} else if len(snapshot) > maxBroadcast {
		select {
		case d.changed <- struct{}{}:
		default:
		}
	}
}

func (d *delegate) NodeMeta(limit int) []byte {
	if d.delta != nil && limit >= len(d.delta.id) {
		return d.delta.id[:]
	}
	return nil
}

func (d *delegate) LocalState(bool) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshot
}

func (d *delegate) GetBroadcasts(overhead, limit int) [][]byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.remaining == 0 || len(d.snapshot)+overhead > limit {
		return nil
	}
	d.remaining--
	return [][]byte{d.snapshot}
}

func (d *delegate) NotifyMsg(data []byte) {
	if bytes.HasPrefix(data, []byte(deltaMagic)) {
		if d.delta != nil {
			d.delta.receive(data)
		}
		return
	}
	if len(data) <= maxBroadcast {
		d.MergeRemoteState(bytes.Clone(data), false)
	}
}

func (d *delegate) MergeRemoteState(data []byte, _ bool) {
	if len(data) == 0 || len(data) > maxState {
		return
	}
	// TCP push/pull supplies an owned buffer and repairs dropped updates.
	select {
	case d.incoming <- data:
	default:
	}
}
