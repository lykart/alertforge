// Package amimport assesses an offline Alertmanager configuration.
package amimport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"

	"github.com/lykart/alertforge/internal/rules"
)

const baseline = "v0.35.1"

type Report struct {
	Baseline    string          `json:"baseline"`
	Importer    string          `json:"importer"`
	Deployable  bool            `json:"deployable"`
	Diagnostics []Diagnostic    `json:"diagnostics"`
	Candidate   *rules.Document `json:"candidate"`
}

type Diagnostic struct {
	Source  string `json:"source"`
	Target  string `json:"target"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

func (r Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Alertmanager %s, importer %s — offline assessment only; not deployable\n", r.Baseline, r.Importer)
	for _, d := range r.Diagnostics {
		fmt.Fprintf(&b, "%s -> %s: %s: %s\n", d.Source, d.Target, d.Outcome, d.Reason)
	}
	if r.Candidate != nil {
		fmt.Fprintf(&b, "Candidate: %d selection rules (see JSON for expressions)\n", len(r.Candidate.Rules))
	}
	return b.String()
}

func (r *Report) add(path, outcome, reason string) {
	r.Diagnostics = append(r.Diagnostics, Diagnostic{path, "-", outcome, reason})
}

func (r *Report) fail(path, reason string) (Report, error) {
	r.add(path, "invalid", reason)
	return *r, errors.New(reason)
}

type inputs struct {
	root      *os.Root
	file, dir string
	remaining int64
	filesLeft int
}

func Import(ctx context.Context, root, filename, version, amtool string) (Report, error) {
	return ImportWithMatcherMode(ctx, root, filename, version, amtool, MatcherFallback)
}

func ImportWithMatcherMode(ctx context.Context, root, filename, version, amtool, mode string) (result Report, err error) {
	r := Report{Baseline: baseline, Importer: "v1alpha1"}
	parser, feature := r.matcherParser(mode)
	if parser == nil {
		return r.fail("deployment.matcher_mode", "expected fallback, classic or utf8-strict")
	}
	if version != baseline {
		return r.fail("baseline", "explicit baseline v0.35.1 required")
	}
	if root == "" || !filepath.IsLocal(filename) || strings.ContainsAny(filename, `*?[\`) {
		return r.fail("source", "explicit root and local configuration filename required")
	}
	src, err := os.OpenRoot(root)
	if err != nil {
		return r.fail("source", "cannot open source root")
	}
	defer func() { _ = src.Close() }()
	s := inputs{root: src, file: filepath.Clean(filename), remaining: 16 << 20, filesLeft: 257}
	data, err := s.read(s.file)
	if err != nil {
		return r.fail("source", "expected a regular configuration file inside root, at most 1 MiB")
	}
	cfg := parse(data, 80, 1<<20)
	if cfg == nil {
		return r.fail("source", "expected one YAML mapping without aliases, tags, merges or duplicate keys")
	}
	private, err := os.MkdirTemp("", "alertforge-import-")
	if err != nil {
		return r.fail("source", "cannot create private validation directory")
	}
	defer func() {
		if os.RemoveAll(private) != nil {
			result.Candidate = nil
			result, err = result.fail("source", "cannot remove private validation directory")
		}
	}()
	s.dir = filepath.Join(private, "source")
	if !s.stage(s.file, data) {
		return r.fail("source", "cannot stage configuration")
	}
	if !r.assess(cfg, s.reference) {
		return r.fail("source", "unresolved input or unsupported configuration structure")
	}
	bin, err := filepath.Abs(amtool)
	if amtool == "" || err != nil {
		return r.fail("amtool", "explicit amtool executable required")
	}
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = s.dir
		cmd.Env = []string{"HOME=" + private, "TZ=UTC"}
		return cmd
	}
	out, err := command("--version").CombinedOutput()
	if err != nil || !regexp.MustCompile(`^amtool, version v?0\.35\.1(?: \([^\r\n]*\))?\r?(?:\n|$)`).Match(out) {
		return r.fail("amtool", "cannot verify amtool v0.35.1")
	}
	args := []string{"check-config", "./" + s.file}
	if feature != "" {
		args = append([]string{"--enable-feature=" + feature}, args...)
	}
	if command(args...).Run() != nil {
		return r.fail("source", "amtool check-config failed")
	}
	r.add("source", "preserved", "pinned amtool accepted the source; server behavior unverified")
	return r.translate(field(cfg, "route"), field(cfg, "receivers"), parser)
}

func parse(data []byte, depth, nodes int) *yaml.Node {
	var doc yaml.Node
	loader, err := yaml.NewLoader(bytes.NewReader(data), yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(depth))))
	if err != nil || loader.Load(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode ||
		!simple(doc.Content[0], depth, &nodes) || loader.Load(new(yaml.Node)) != io.EOF {
		return nil
	}
	return doc.Content[0]
}

func simple(n *yaml.Node, depth int, nodes *int) bool {
	if depth < 0 || *nodes <= len(n.Content) || n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	*nodes--
	seen := map[string]bool{}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			if c.Kind != yaml.ScalarNode || c.ShortTag() != "!!str" || seen[c.Value] {
				return false
			}
			seen[c.Value] = true
		}
		if !simple(c, depth-1, nodes) {
			return false
		}
	}
	return true
}

func field(n *yaml.Node, key string) *yaml.Node {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

func (s *inputs) read(name string) ([]byte, error) {
	limit := s.remaining
	if name == s.file {
		limit = min(limit, 1<<20)
	}
	info, err := s.root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit || s.filesLeft == 0 {
		return nil, fs.ErrInvalid
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fs.ErrInvalid
	}
	s.remaining -= int64(len(data))
	s.filesLeft--
	return data, nil
}

func (s inputs) stage(name string, data []byte) bool {
	dst := filepath.Join(s.dir, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return false
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) {
		previous, err := os.ReadFile(dst)
		return err == nil && bytes.Equal(previous, data)
	}
	if err != nil {
		return false
	}
	_, err = f.Write(data)
	return f.Close() == nil && err == nil
}

// Glob normally ignores directory read errors, including blocked symlinks.
type globFS struct {
	fs.FS
	failed bool
}

func (g *globFS) Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(g.FS, name)
}

func (g *globFS) ReadDir(name string) ([]fs.DirEntry, error) {
	info, err := fs.Stat(g.FS, name)
	if err == nil && !info.IsDir() {
		return nil, nil
	}
	entries, err := fs.ReadDir(g.FS, name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		g.failed = true
	}
	return entries, err
}

func (s *inputs) reference(ref string, template, output bool) bool {
	if ref == "" || filepath.IsAbs(ref) || strings.Contains(ref, `\`) {
		return false
	}
	name := filepath.Join(filepath.Dir(s.file), ref)
	if !filepath.IsLocal(name) {
		return false
	}
	if template {
		tree := &globFS{FS: s.root.FS()}
		matches, err := fs.Glob(tree, name)
		if err != nil || tree.failed || len(matches) == 0 || len(matches) > s.filesLeft {
			return false
		}
		for _, m := range matches {
			data, err := s.read(m)
			if err != nil || !s.stage(m, data) {
				return false
			}
		}
		return true
	}
	info, err := s.root.Stat(name)
	if output && errors.Is(err, fs.ErrNotExist) {
		parent, err := s.root.Stat(filepath.Dir(name))
		return err == nil && parent.IsDir()
	}
	return err == nil && info.Mode().IsRegular()
}
