package multiagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

type Status string

const (
	StatusCompleted      Status = "completed"
	StatusHandoff        Status = "handoff"
	StatusNeedsHuman     Status = "needs_human"
	StatusFailed         Status = "failed"
	StatusBudgetExceeded Status = "budget_exceeded"
	StatusHandoffLimit   Status = "handoff_limit_exceeded"
)

type Evidence struct {
	Claim  string `json:"claim"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

type Handoff struct {
	Status     Status     `json:"status"`
	Evidence   []Evidence `json:"evidence"`
	Confidence float64    `json:"confidence"`
	Artifacts  []string   `json:"artifacts"`
	NextAction string     `json:"next_action"`
	NextExpert string     `json:"next_expert,omitempty"`
	Answer     string     `json:"answer,omitempty"`
	// Agent is attached by the trusted supervisor; DecodeHandoff rejects it in model output.
	Agent string `json:"agent,omitempty"`
}

type handoffWire struct {
	Status     Status     `json:"status"`
	Evidence   []Evidence `json:"evidence"`
	Confidence *float64   `json:"confidence"`
	Artifacts  []string   `json:"artifacts"`
	NextAction string     `json:"next_action"`
	NextExpert string     `json:"next_expert,omitempty"`
	Answer     string     `json:"answer,omitempty"`
}

func DecodeHandoff(raw string) (Handoff, error) {
	var wire handoffWire
	if err := decodeStrictJSON(raw, &wire); err != nil {
		return Handoff{}, fmt.Errorf("decode handoff: %w", err)
	}
	if wire.Confidence == nil {
		return Handoff{}, errors.New("handoff confidence is required")
	}
	handoff := Handoff{
		Status: wire.Status, Evidence: wire.Evidence, Confidence: *wire.Confidence,
		Artifacts: wire.Artifacts, NextAction: wire.NextAction,
		NextExpert: wire.NextExpert, Answer: wire.Answer,
	}
	if err := handoff.Validate(); err != nil {
		return Handoff{}, err
	}
	return handoff, nil
}

func (h Handoff) Validate() error {
	switch h.Status {
	case StatusCompleted, StatusHandoff, StatusNeedsHuman, StatusFailed:
	default:
		return fmt.Errorf("invalid handoff status %q", h.Status)
	}
	if h.Evidence == nil {
		return errors.New("handoff evidence is required and must be an array")
	}
	if h.Artifacts == nil {
		return errors.New("handoff artifacts is required and must be an array")
	}
	if math.IsNaN(h.Confidence) || h.Confidence < 0 || h.Confidence > 1 {
		return errors.New("handoff confidence must be a number between 0 and 1")
	}
	if strings.TrimSpace(h.NextAction) == "" {
		return errors.New("handoff next_action is required")
	}
	if h.Status == StatusHandoff && strings.TrimSpace(h.NextExpert) == "" {
		return errors.New("handoff next_expert is required for handoff status")
	}
	if h.Status == StatusCompleted && strings.TrimSpace(h.Answer) == "" {
		return errors.New("handoff answer is required for completed status")
	}
	for _, evidence := range h.Evidence {
		claimBlank := strings.TrimSpace(evidence.Claim) == ""
		valueBlank := strings.TrimSpace(evidence.Value) == ""
		sourceBlank := strings.TrimSpace(evidence.Source) == ""
		if claimBlank || valueBlank || sourceBlank {
			return errors.New("evidence claim, value and source are required")
		}
	}
	return nil
}

func decodeStrictJSON(raw string, target any) error {
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}
