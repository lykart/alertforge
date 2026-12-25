package gossip

import (
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/hashicorp/memberlist"
)

type deadlineTransport struct{ *memberlist.NetTransport }

// SendReliable sets a dial timeout but no write deadline in memberlist v0.5.4.
func (t deadlineTransport) DialAddressTimeout(a memberlist.Address, timeout time.Duration) (net.Conn, error) {
	conn, err := t.NetTransport.DialAddressTimeout(a, timeout)
	if err != nil {
		return nil, err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func configureTransport(cfg *memberlist.Config) error {
	nc := &memberlist.NetTransportConfig{
		BindAddrs: []string{cfg.BindAddr}, BindPort: cfg.BindPort, Logger: log.New(io.Discard, "", 0),
	}
	// Match memberlist's retries when TCP and UDP race for an ephemeral port.
	for attempt := 1; ; attempt++ {
		nt, err := memberlist.NewNetTransport(nc)
		if err != nil {
			if attempt < 10 && cfg.BindPort == 0 && strings.Contains(err.Error(), "address already in use") {
				continue
			}
			return err
		}
		if cfg.BindPort == 0 {
			cfg.BindPort = nt.GetAutoBindPort()
			if cfg.AdvertisePort == 0 {
				cfg.AdvertisePort = cfg.BindPort
			}
		}
		cfg.Transport = deadlineTransport{nt}
		return nil
	}
}
