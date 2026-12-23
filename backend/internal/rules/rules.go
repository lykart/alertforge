// Package rules matches recorded changes against ordered, side-effect-free CEL rules.
package rules

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"

	"github.com/lykart/alertforge/internal/history"
)

const (
	maxDocumentBytes = 256 << 10
	maxRules         = 100
	maxMatchBytes    = 2048
	maxNodes         = 128
	maxDepth         = 32
	maxCost          = 10000
	maxEntries       = 256
	maxInputBytes    = 64 << 10
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type Document struct {
	APIVersion string `yaml:"apiVersion" json:"apiVersion"`
	Kind       string `yaml:"kind" json:"kind"`
	Rules      []Rule `yaml:"rules" json:"rules"`
}

type Rule struct {
	Name     string `yaml:"name" json:"name"`
	Match    string `yaml:"match" json:"match"`
	Receiver string `yaml:"receiver,omitempty" json:"receiver,omitempty"`
}

type Decision struct {
	Name     string `json:"name"`
	Receiver string `json:"receiver,omitempty"`
}

type Set struct {
	rules []compiledRule
}

type compiledRule struct {
	decision Decision
	program  cel.Program
}

func Parse(data []byte) (*Set, error) {
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("document exceeds %d bytes", maxDocumentBytes)
	}
	var root yaml.Node
	if err := yaml.Load(data, &root, yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(8)))); err != nil {
		return nil, fmt.Errorf("invalid rule document: %w", err)
	}
	if err := checkMapping(root.Content[0], ""); err != nil {
		return nil, err
	}
	var doc Document
	if err := root.Load(&doc, yaml.WithKnownFields(), yaml.WithUniqueKeys()); err != nil {
		return nil, fmt.Errorf("invalid rule document: %w", err)
	}
	return Compile(doc)
}

// Check scalar tags before decoding: YAML otherwise coerces numbers and booleans to strings.
func checkMapping(node *yaml.Node, path string) error {
	if node.Kind != yaml.MappingNode || node.ShortTag() != "!!map" {
		if path == "" {
			path = "document"
		}
		return fmt.Errorf("%s must be a mapping", path)
	}
	seen := make(map[string]bool)
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
			return fmt.Errorf("%s line %d: expected string key", path, key.Line)
		}
		field := key.Value
		if path != "" {
			field = path + "." + field
		}
		if seen[field] {
			return fmt.Errorf("%s: duplicate field", field)
		}
		seen[field] = true
		if path == "" && field == "rules" {
			if value.Kind != yaml.SequenceNode || value.ShortTag() != "!!seq" || len(value.Content) > maxRules {
				return fmt.Errorf("rules must be a sequence of at most %d entries", maxRules)
			}
			for j, rule := range value.Content {
				if err := checkMapping(rule, fmt.Sprintf("rules[%d]", j)); err != nil {
					return err
				}
			}
			continue
		}
		if path == "" && field != "apiVersion" && field != "kind" ||
			path != "" && key.Value != "name" && key.Value != "match" && key.Value != "receiver" {
			return fmt.Errorf("%s: unknown field", field)
		}
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" || strings.TrimSpace(value.Value) == "" {
			return fmt.Errorf("%s must be a non-empty string", field)
		}
	}
	return nil
}

func Compile(doc Document) (*Set, error) {
	if doc.APIVersion != "alertforge.io/v1alpha1" {
		return nil, errors.New("apiVersion must be alertforge.io/v1alpha1")
	}
	if doc.Kind != "RuleSet" {
		return nil, errors.New("kind must be RuleSet")
	}
	if len(doc.Rules) == 0 || len(doc.Rules) > maxRules {
		return nil, fmt.Errorf("rules must contain 1 to %d entries", maxRules)
	}
	stringsMap := cel.MapType(cel.StringType, cel.StringType)
	env, err := cel.NewEnv(
		cel.Variable("labels", stringsMap), cel.Variable("annotations", stringsMap),
		cel.Variable("source", cel.StringType), cel.Variable("status", cel.StringType),
		cel.Variable("kind", cel.StringType), cel.Variable("observedAt", cel.TimestampType),
		cel.DefaultUTCTimeZone(true), cel.ParserRecursionLimit(maxDepth),
		cel.ClearMacros(), cel.Macros(cel.HasMacro, cel.AllMacro, cel.ExistsMacro),
		cel.ASTValidators(cel.ValidateRegexLiterals()),
	)
	if err != nil {
		return nil, err
	}
	set := &Set{}
	names := make(map[string]int)
	for i, r := range doc.Rules {
		if !identifier.MatchString(r.Name) {
			return nil, fmt.Errorf("rules[%d].name: expected ID matching %s", i, identifier)
		}
		if prev, ok := names[r.Name]; ok {
			return nil, fmt.Errorf("rules[%d].name: duplicate of rules[%d].name", i, prev)
		}
		names[r.Name] = i
		if r.Receiver != "" && !identifier.MatchString(r.Receiver) {
			return nil, fmt.Errorf("rules[%d].receiver: expected ID matching %s", i, identifier)
		}
		program, err := compileMatch(env, r.Match)
		if err != nil {
			return nil, fmt.Errorf("rules[%d].match: %w", i, err)
		}
		set.rules = append(set.rules, compiledRule{Decision{r.Name, r.Receiver}, program})
	}
	return set, nil
}

func compileMatch(env *cel.Env, match string) (cel.Program, error) {
	if len(match) > maxMatchBytes || !utf8.ValidString(match) || strings.TrimSpace(match) == "" {
		return nil, fmt.Errorf("expected non-empty UTF-8 expression of at most %d bytes", maxMatchBytes)
	}
	parsed, issues := env.Parse(match)
	if issues.Err() != nil {
		return nil, issues.Err()
	}
	tree := parsed.NativeRep()
	heights := ast.Heights(tree)
	if len(heights) > maxNodes || heights[tree.Expr().ID()] > maxDepth {
		return nil, fmt.Errorf("expression exceeds %d nodes or depth %d", maxNodes, maxDepth)
	}
	var invalid error
	ast.PreOrderVisit(tree.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		switch e.Kind() {
		case ast.ComprehensionKind:
			if e.AsComprehension().IterRange().Kind() != ast.ListKind {
				invalid = errors.New("all and exists require a list literal")
			}
		case ast.CallKind:
			call := e.AsCall()
			// Timestamp getters with a zone consult the host's timezone database.
			if strings.HasPrefix(call.FunctionName(), "get") && len(call.Args()) != 0 {
				invalid = errors.New("timestamp getters must use UTC without a timezone argument")
			}
			if call.FunctionName() == "matches" {
				args := call.Args()
				if len(args) == 0 || args[len(args)-1].Kind() != ast.LiteralKind {
					invalid = errors.New("matches requires a literal pattern")
				}
			}
		}
	}))
	if invalid != nil {
		return nil, invalid
	}
	checked, issues := env.Check(parsed)
	if issues.Err() != nil {
		return nil, issues.Err()
	}
	if !checked.OutputType().IsExactType(cel.BoolType) {
		return nil, fmt.Errorf("expected bool, got %s", checked.OutputType())
	}
	return env.Program(checked, cel.CostLimit(maxCost), cel.InterruptCheckFrequency(16))
}

// Evaluate returns all matches in declaration order or no decisions on error.
func (s *Set) Evaluate(ctx context.Context, change history.Change) ([]Decision, error) {
	return s.EvaluateWhere(ctx, change, nil)
}

// EvaluateWhere skips rules that do not apply to the observation window.
func (s *Set) EvaluateWhere(ctx context.Context, change history.Change, eligible func(int) bool) ([]Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := change.Alert
	size := len(a.SourceID) + len(a.Status) + len(change.Kind)
	for _, fields := range []map[string]string{a.Labels, a.Annotations} {
		if len(fields) > maxEntries {
			return nil, fmt.Errorf("labels and annotations must each contain at most %d entries", maxEntries)
		}
		for k, v := range fields {
			size += len(k) + len(v)
		}
	}
	if size > maxInputBytes {
		return nil, fmt.Errorf("change input exceeds %d bytes", maxInputBytes)
	}
	input := map[string]any{
		"labels": a.Labels, "annotations": a.Annotations,
		"source": a.SourceID, "status": string(a.Status),
		"kind": change.Kind, "observedAt": change.ObservedAt.UTC(),
	}
	out := make([]Decision, 0)
	for i, r := range s.rules {
		if eligible != nil && !eligible(i) {
			continue
		}
		result, _, err := r.program.ContextEval(ctx, input)
		if cause := ctx.Err(); cause != nil {
			return nil, cause
		}
		if err != nil {
			return nil, fmt.Errorf("rules[%d].match (%s): %w", i, r.decision.Name, err)
		}
		if result == types.True {
			out = append(out, r.decision)
		}
	}
	return out, nil
}
