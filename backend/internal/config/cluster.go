package config

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Cluster struct {
	Mode        string        `yaml:"mode"`
	Name        string        `yaml:"name"`
	Node        string        `yaml:"node"`
	Bind        string        `yaml:"bind"`
	Advertise   string        `yaml:"advertise"`
	Peers       []string      `yaml:"peers"`
	KeyFile     string        `yaml:"key_file"`
	PeerTimeout time.Duration `yaml:"peer_timeout"`
}

func (cfg *Config) validateCluster(listen, internalListen string) error {
	c := cfg.Cluster
	if c.Mode != "gossip" {
		return errors.New("cluster.mode must be gossip")
	}
	if cfg.Storage.State.Driver != "sqlite" || cfg.Storage.History != nil {
		return errors.New("cluster requires standalone SQLite storage")
	}
	if cfg.Companion != nil || cfg.Gateway != nil {
		return errors.New("cluster cannot be combined with companion or gateway")
	}
	if !sourceIDPattern.MatchString(c.Name) || !sourceIDPattern.MatchString(c.Node) {
		return fmt.Errorf("cluster.name and cluster.node must match %s", sourceIDPattern)
	}
	if c.KeyFile == "" || strings.ContainsFunc(c.KeyFile, unicode.IsControl) {
		return errors.New("cluster.key_file requires a file path")
	}
	if c.PeerTimeout == 0 {
		c.PeerTimeout = 5 * time.Second
	}
	bind, err := validateListen(c.Bind, "cluster.bind")
	if err != nil {
		return err
	}
	host, port, _ := net.SplitHostPort(bind)
	if strings.HasPrefix(c.Bind, ":") {
		c.Bind = net.JoinHostPort("0.0.0.0", port)
	}
	for _, http := range []string{listen, internalListen} {
		h, p, _ := net.SplitHostPort(http)
		if port == p && (host == "" || h == "" || host == h) {
			return errors.New("cluster.bind conflicts with server.listen or server.internal_listen")
		}
	}
	if c.Advertise == "" {
		c.Advertise = bind
	}
	advertise, err := validateListen(c.Advertise, "cluster.advertise")
	if err != nil {
		return err
	}
	if strings.HasPrefix(advertise, ":") {
		return errors.New("cluster.advertise requires a non-wildcard IP address and port")
	}
	for i, peer := range c.Peers {
		if !validPeer(peer) {
			return fmt.Errorf("cluster.peers[%d] requires a host and port", i)
		}
	}
	return nil
}

var peerLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func validPeer(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsUnspecified()
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 || strings.HasPrefix(address, "[") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !peerLabel.MatchString(label) {
			return false
		}
	}
	return true
}
