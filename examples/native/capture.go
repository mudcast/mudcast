// Package native demonstrates a fail-closed integration at a MUD's output
// dispatcher. Classify messages before combining them into a Telnet buffer.
// Each Capture belongs to one player and runs on that player's event loop.
package native

import (
	"context"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type Class int

const (
	Unknown Class = iota
	PublicRoom
	PublicCombat
	Private
	Party
	Staff
	Secret
)

// Sink is implemented by *mudcast.Producer. Queue work away from the game
// tick only after classification. Never enqueue raw private output.
type Sink interface {
	EmitOutput(context.Context, []byte, string) error
	EmitGMCP(context.Context, string, any, string) error
	EmitAgentTrace(context.Context, mudcast.AgentTracePayload, string) error
}

var _ Sink = (*mudcast.Producer)(nil)

type Capture struct {
	Producer       Sink
	Playing        bool
	Consented      bool
	Blackout       bool
	ShareVitals    bool
	ShareDecisions bool
}

func (c Capture) enabled() bool { return c.Producer != nil && c.Playing && c.Consented && !c.Blackout }

func (c Capture) Output(ctx context.Context, class Class, text string) error {
	if !c.enabled() || (class != PublicRoom && class != PublicCombat) {
		return nil
	}
	return c.Producer.EmitOutput(ctx, []byte(text), "")
}

// Build sidebands afresh. Never forward an arbitrary GMCP message.
func (c Capture) Vitals(ctx context.Context, hp, maxHP int) error {
	if !c.enabled() || !c.ShareVitals {
		return nil
	}
	return c.Producer.EmitGMCP(ctx, "Char.Vitals", map[string]int{"hp": hp, "maxhp": maxHP}, "")
}

// Only an approved public action label crosses this boundary. Neither
// free-form command arguments nor model context are accepted.
func (c Capture) Decision(ctx context.Context, step int, action string) error {
	if !c.enabled() || !c.ShareDecisions {
		return nil
	}
	switch action {
	case "look", "rest", "buy bread":
		return c.Producer.EmitAgentTrace(ctx, mudcast.AgentTracePayload{Step: step, Choice: action}, "")
	}
	return nil
}
