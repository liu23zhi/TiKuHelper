package extensionlogs

import (
	"bytes"
	"encoding/json"
	"math"
	"time"
)

// Empty MaxUnit is the original max_gb representation. Keep its wire and disk
// format for installed clients. A zero limit disables only that dimension.
type Policy struct {
	Enabled       bool
	RetentionDays int
	MaxSize       int64
	MaxUnit       string
}

// Pointers distinguish an explicit zero from an incomplete settings request.
type PolicyInput struct {
	Enabled       *bool   `json:"enabled,omitempty"`
	RetentionDays *int    `json:"retention_days,omitempty"`
	MaxGB         *int64  `json:"max_gb,omitempty"`
	MaxSize       *int64  `json:"max_size,omitempty"`
	MaxUnit       *string `json:"max_unit,omitempty"`
}

func (in PolicyInput) Policy() (Policy, error) {
	if in.Enabled == nil || in.RetentionDays == nil {
		return Policy{}, ErrPolicy
	}
	p := Policy{Enabled: *in.Enabled, RetentionDays: *in.RetentionDays}
	switch {
	case in.MaxGB != nil && in.MaxSize == nil && in.MaxUnit == nil:
		p.MaxSize = *in.MaxGB
	case in.MaxGB == nil && in.MaxSize != nil && in.MaxUnit != nil && *in.MaxUnit != "":
		p.MaxSize, p.MaxUnit = *in.MaxSize, *in.MaxUnit
	default:
		return Policy{}, ErrPolicy
	}
	if !p.valid() {
		return Policy{}, ErrPolicy
	}
	return p, nil
}

func (p Policy) MarshalJSON() ([]byte, error) {
	out := PolicyInput{Enabled: &p.Enabled, RetentionDays: &p.RetentionDays}
	if p.MaxUnit == "" {
		out.MaxGB = &p.MaxSize
	} else {
		out.MaxSize, out.MaxUnit = &p.MaxSize, &p.MaxUnit
	}
	return json.Marshal(out)
}

func (p *Policy) UnmarshalJSON(raw []byte) error {
	// Older settings files predate the switch. Explicit null never enables it.
	enabled := true
	in := PolicyInput{Enabled: &enabled}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return err
	}
	value, err := in.Policy()
	if err == nil {
		*p = value
	}
	return err
}

func (p Policy) Unit() string {
	if p.MaxUnit == "" {
		return "GB"
	}
	return p.MaxUnit
}

func (p Policy) scale(gb int64) int64 {
	switch p.Unit() {
	case "KB":
		return 1_000
	case "MB":
		return 1_000_000
	case "GB":
		return gb
	case "TB":
		return 1_000_000_000_000
	default:
		return 0
	}
}
func (p Policy) valid() bool {
	unit := p.scale(1_000_000_000)
	return p.RetentionDays >= 0 && p.RetentionDays <= int(math.MaxInt64/(24*time.Hour)) && unit > 0 && p.MaxSize >= 0 && p.MaxSize <= math.MaxInt64/unit
}
func (p Policy) budget(gb int64) int64 {
	if p.MaxSize == 0 {
		return math.MaxInt64
	}
	return p.MaxSize * p.scale(gb)
}
func (p Policy) age() time.Duration { return time.Duration(p.RetentionDays) * 24 * time.Hour }
func (p Policy) cutoff(now time.Time) time.Time {
	if p.RetentionDays == 0 {
		return time.Time{}
	}
	return now.Add(-p.age())
}
