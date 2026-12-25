package gossip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/memberlist"
)

type Config struct {
	Name, Cluster, Bind, Advertise string
	Peers                          []string
	Key                            []byte
}

// State merges must tolerate repeated and out-of-order snapshots.
type State interface {
	Snapshot(context.Context) ([]byte, error)
	Merge(context.Context, []byte) error
}

type Peer struct {
	list    *memberlist.Memberlist
	nodes   *membership
	cancel  context.CancelFunc
	workers sync.WaitGroup
	once    sync.Once
	err     error
}

func Start(ctx context.Context, c Config, state State) (*Peer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if state == nil || strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Cluster) == "" ||
		len(c.Cluster) > memberlist.LabelMaxSize {
		return nil, errors.New("gossip requires state, node name and a valid cluster label")
	}
	if len(c.Key) != 16 && len(c.Key) != 24 && len(c.Key) != 32 {
		return nil, errors.New("gossip key must contain 16, 24 or 32 bytes")
	}
	bind, err := netip.ParseAddrPort(c.Bind)
	if err != nil {
		return nil, fmt.Errorf("gossip bind: %w", err)
	}
	cfg := memberlist.DefaultLANConfig()
	cfg.Name, cfg.Label, cfg.SecretKey = c.Name, c.Cluster, bytes.Clone(c.Key)
	cfg.BindAddr, cfg.BindPort = bind.Addr().String(), int(bind.Port())
	cfg.AdvertisePort = cfg.BindPort
	if c.Advertise != "" {
		addr, err := netip.ParseAddrPort(c.Advertise)
		if err != nil || addr.Addr().IsUnspecified() || addr.Port() == 0 {
			return nil, errors.New("invalid gossip advertise address")
		}
		cfg.AdvertiseAddr, cfg.AdvertisePort = addr.Addr().String(), int(addr.Port())
	}
	d := &delegate{incoming: make(chan []byte, 4), changed: make(chan struct{}, 1)}
	nodes := &membership{addresses: make(map[string]string), sessions: make(map[session]*memberlist.Node)}
	cfg.Events = nodes
	cfg.Delegate = d
	cfg.LogOutput = io.Discard
	cfg.GossipInterval = 100 * time.Millisecond
	cfg.PushPullInterval = 3 * time.Second
	cfg.TCPTimeout = 2 * time.Second
	cfg.DeadNodeReclaimTime = 5 * time.Second
	deltas, ok := state.(Deltas)
	if ok {
		d.delta = newExchange()
		// packPage already handles compression. Avoid LZW on each fragment under the TCP deadline.
		cfg.EnableCompression = false
		cfg.PushPullInterval = 30 * time.Second
		if err := configureTransport(cfg); err != nil {
			return nil, fmt.Errorf("start gossip transport: %w", err)
		}
	}
	list, err := memberlist.Create(cfg)
	if err != nil {
		if cfg.Transport != nil {
			_ = cfg.Transport.Shutdown()
		}
		return nil, fmt.Errorf("start gossip: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	p := &Peer{list: list, nodes: nodes, cancel: cancel}
	p.workers.Go(func() { d.run(ctx, state) })
	p.workers.Go(func() { p.push(ctx, c.Name, d.changed) })
	if ok {
		p.workers.Go(func() { d.delta.run(ctx, p, deltas) })
	}
	if seeds := slices.Clone(c.Peers); len(seeds) > 0 {
		p.workers.Go(func() { p.rejoin(ctx, seeds) })
	}
	context.AfterFunc(ctx, func() { _ = p.Close() })
	return p, nil
}

func (p *Peer) push(ctx context.Context, local string, changed <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
		// Join performs a full push/pull with stream deadlines, unlike SendReliable.
		var sends sync.WaitGroup
		slots := make(chan struct{}, 4)
		for name, addr := range p.Addresses() {
			if name == local || ctx.Err() != nil {
				continue
			}
			slots <- struct{}{}
			sends.Go(func() {
				defer func() { <-slots }()
				_, _ = p.list.Join([]string{addr})
			})
		}
		sends.Wait()
	}
}

func (p *Peer) rejoin(ctx context.Context, seeds []string) {
	// A partition can leave multiple live members on either side.
	for round := 0; ; round++ {
		var live []string
		if round%6 != 0 {
			live = slices.Collect(maps.Values(p.Addresses()))
		}
		for _, addr := range seeds {
			if ctx.Err() != nil {
				return
			}
			if !slices.Contains(live, addr) {
				_, _ = p.list.Join([]string{addr})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (p *Peer) Members() []string {
	return slices.Sorted(maps.Keys(p.Addresses()))
}

func (p *Peer) Addresses() map[string]string {
	p.nodes.mu.Lock()
	defer p.nodes.mu.Unlock()
	return maps.Clone(p.nodes.addresses)
}

// Memberlist updates node pointers in place, so copy addresses during events.
type membership struct {
	mu        sync.Mutex
	addresses map[string]string
	sessions  map[session]*memberlist.Node
}

func (m *membership) NotifyJoin(n *memberlist.Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addresses[n.Name] = n.Address()
	m.removeSession(n.Name)
	if len(n.Meta) == len(session{}) && bytes.HasPrefix(n.Meta, []byte(deltaMagic)) {
		m.sessions[session(n.Meta)] = &memberlist.Node{Name: n.Name, Addr: bytes.Clone(n.Addr), Port: n.Port}
	}
}

func (m *membership) removeSession(name string) {
	maps.DeleteFunc(m.sessions, func(_ session, n *memberlist.Node) bool { return n.Name == name })
}

func (m *membership) NotifyUpdate(n *memberlist.Node) { m.NotifyJoin(n) }

func (m *membership) NotifyLeave(n *memberlist.Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.addresses, n.Name)
	m.removeSession(n.Name)
}

func (p *Peer) Close() error {
	p.once.Do(func() {
		p.cancel()
		p.workers.Wait()
		p.err = errors.Join(p.list.Leave(time.Second), p.list.Shutdown())
	})
	return p.err
}
