package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"go.yaml.in/yaml/v4"
)

const maxBytes = 1 << 20

type Config struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Server     struct {
		Listen string `yaml:"listen"`
	} `yaml:"server"`
}

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return Config{}, err
	}
	if len(data) > maxBytes {
		return Config{}, errors.New("configuration exceeds 1 MiB")
	}
	return parse(data)
}

func parse(data []byte) (Config, error) {
	var doc yaml.Node
	if err := yaml.Load(data, &doc); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	if err := checkKeys(&doc); err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := doc.Load(&cfg, yaml.WithKnownFields(), yaml.WithUniqueKeys()); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	if cfg.APIVersion != "alertforge.io/v1alpha1" || cfg.Kind != "Configuration" {
		return Config{}, errors.New("expected apiVersion alertforge.io/v1alpha1 and kind Configuration")
	}
	host, port, err := net.SplitHostPort(cfg.Server.Listen)
	if err != nil || (host != "" && net.ParseIP(host) == nil) {
		return Config{}, errors.New("server.listen must be an IP address and port or :port")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return Config{}, errors.New("server.listen port must be between 1 and 65535")
	}
	return cfg, nil
}

func checkKeys(node *yaml.Node) error {
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && child.ShortTag() != "!!str" {
			return fmt.Errorf("line %d: configuration keys must be strings", child.Line)
		}
		if err := checkKeys(child); err != nil {
			return err
		}
	}
	return nil
}
