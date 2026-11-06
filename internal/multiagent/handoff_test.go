package multiagent

import (
	"math"
	"strings"
	"testing"
)

func TestDecodeHandoffRequiredContract(t *testing.T) {
	raw := `{
		"status":"handoff",
		"evidence":[{"claim":"risk","value":"high","source":"review"}],
		"confidence":0.75,
		"artifacts":["review.md"],
		"next_action":"设计边界测试",
		"next_expert":"tester"
	}`
	handoff, err := DecodeHandoff(raw)
	if err != nil {
		t.Fatal(err)
	}
	if handoff.Status != StatusHandoff || handoff.NextExpert != "tester" {
		t.Fatalf("unexpected handoff: %+v", handoff)
	}
	if len(handoff.Evidence) != 1 || handoff.Evidence[0].Claim != "risk" {
		t.Fatalf("evidence was not preserved: %+v", handoff.Evidence)
	}
}

func TestDecodeHandoffRejectsInvalidPayload(t *testing.T) {
	valid := `{"status":"completed","evidence":[],"confidence":0.8,"artifacts":[],"next_action":"归档","answer":"完成"}`
	tests := map[string]string{
		"missing status":         `{"evidence":[],"confidence":0.8,"artifacts":[],"next_action":"归档","answer":"完成"}`,
		"missing evidence":       `{"status":"completed","confidence":0.8,"artifacts":[],"next_action":"归档","answer":"完成"}`,
		"missing confidence":     `{"status":"completed","evidence":[],"artifacts":[],"next_action":"归档","answer":"完成"}`,
		"missing artifacts":      `{"status":"completed","evidence":[],"confidence":0.8,"next_action":"归档","answer":"完成"}`,
		"missing next action":    `{"status":"completed","evidence":[],"confidence":0.8,"artifacts":[],"answer":"完成"}`,
		"unknown field":          strings.Replace(valid, `"answer":"完成"`, `"answer":"完成","extra":true`, 1),
		"high confidence":        strings.Replace(valid, `"confidence":0.8`, `"confidence":1.1`, 1),
		"negative confidence":    strings.Replace(valid, `"confidence":0.8`, `"confidence":-0.1`, 1),
		"missing handoff target": strings.Replace(valid, `"status":"completed"`, `"status":"handoff"`, 1),
		"blank evidence": `{"status":"completed","evidence":[{"claim":" ","value":"x","source":"y"}],` +
			`"confidence":0.8,"artifacts":[],"next_action":"归档","answer":"完成"}`,
		"trailing JSON": valid + `{}`,
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeHandoff(raw); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestHandoffValidateConfidenceFiniteRange(t *testing.T) {
	handoff := Handoff{
		Status: StatusCompleted, Evidence: []Evidence{}, Artifacts: []string{},
		NextAction: "归档", Answer: "完成", Confidence: math.NaN(),
	}
	if err := handoff.Validate(); err == nil {
		t.Fatal("expected NaN confidence to be rejected")
	}
	for _, confidence := range []float64{0, 1} {
		handoff.Confidence = confidence
		if err := handoff.Validate(); err != nil {
			t.Fatalf("boundary confidence %v must be valid: %v", confidence, err)
		}
	}
}
