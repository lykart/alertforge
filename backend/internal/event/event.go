package event

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPayload = 2 << 20
	maxEvents  = 1000
	maxLabels  = 32
)

type Input struct {
	ID          string            `json:"id"`
	Type        string            `json:"type"`
	OccurredAt  time.Time         `json:"occurredAt"`
	Weight      int64             `json:"weight"`
	DistinctKey string            `json:"distinctKey,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

type Batch struct {
	Events    []Input `json:"events"`
	Heartbeat bool    `json:"heartbeat,omitempty"`
}

var (
	errBatch    = errors.New("invalid event batch")
	typePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
)

func ValidType(s string) bool {
	return typePattern.MatchString(s)
}

var inputDefaults = json.UnmarshalFromFunc(func(d *jsontext.Decoder, i *Input) error {
	type wireInput Input
	i.Weight = 1
	return json.UnmarshalDecode(d, (*wireInput)(i), json.RejectUnknownMembers(true))
})

func Decode(data []byte, at time.Time) (Batch, error) {
	if len(data) > maxPayload {
		return Batch{}, errBatch
	}
	// Reject null and bound collections before allocating the batch.
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		token, err := d.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil || token.Kind() == 'n' || d.StackDepth() > 4 {
			return Batch{}, errBatch
		}
		kind, n := d.StackIndex(d.StackDepth())
		if kind == '[' && n > maxEvents || kind == '{' && n > 2*maxLabels {
			return Batch{}, errBatch
		}
	}
	var b Batch
	if json.Unmarshal(data, &b, json.RejectUnknownMembers(true), json.WithUnmarshalers(inputDefaults)) != nil {
		return Batch{}, errBatch
	}
	for n := range b.Events {
		b.Events[n].OccurredAt = b.Events[n].OccurredAt.UTC()
	}
	if err := Validate(b, at); err != nil {
		return Batch{}, err
	}
	return b, nil
}

func Validate(b Batch, at time.Time) error {
	if at.IsZero() || len(b.Events) > maxEvents || len(b.Events) == 0 && !b.Heartbeat {
		return errBatch
	}
	at = at.UTC()
	first := at.Truncate(24*time.Hour).AddDate(0, 0, -729)
	for _, i := range b.Events {
		if i.ID == "" || len(i.ID) > 256 || !validText(i.ID) || !ValidType(i.Type) ||
			i.OccurredAt.IsZero() || i.OccurredAt.Before(first) || i.OccurredAt.After(at) ||
			i.Weight < 1 || i.Weight > 1_000_000_000 ||
			len(i.DistinctKey) > 256 || !validText(i.DistinctKey) || len(i.Labels) > maxLabels {
			return errBatch
		}
		for k, v := range i.Labels {
			if k == "" || k == "source" || len(k) > 128 || len(v) > 1024 || !validText(k) || !validText(v) {
				return errBatch
			}
		}
	}
	return nil
}

func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// Digest identifies the canonical content of a validated event.
func Digest(i Input) string {
	i.OccurredAt = i.OccurredAt.UTC()
	data, err := json.Marshal(i, json.Deterministic(true))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
