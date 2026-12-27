package main

import (
	"encoding/json"
	"testing"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestMinimalAgentTraceStripsOptInFields(t *testing.T) {
	full := mudcast.AgentTracePayload{Step: 3, Choice: "look", Candidates: []string{"look"}, Goal: "g", Note: "n"}
	b, err := json.Marshal(minimalAgentTrace(full))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || len(m) != 2 || m["step"] != float64(3) || m["choice"] != "look" {
		t.Fatalf("minimal trace = %s, want only step+choice", b)
	}
	if mudcast.AgentHarnessScriptedDemo != "scripted-demo" {
		t.Fatalf("harness constant = %q", mudcast.AgentHarnessScriptedDemo)
	}
}
