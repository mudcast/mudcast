package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type demoStep struct {
	delay  time.Duration
	room   map[string]any
	vitals map[string]any
	agent  *mudcast.AgentTracePayload
	lines  []string
	marker string
}

// minimalAgentTrace strips opt-in detail, leaving the minimal step+choice form.
func minimalAgentTrace(tr mudcast.AgentTracePayload) mudcast.AgentTracePayload {
	tr.Candidates, tr.Goal, tr.Note = nil, "", ""
	return tr
}

func main() {
	ingestURL := flag.String("ingest", "ws://127.0.0.1:8787/v1/ingest", "MUDcast WebSocket ingest URL")
	streamID := flag.String("stream", "pippin-bakery", "Stream ID")
	delaySec := flag.Int("delay", 0, "Stream delay in seconds (set e.g. 5 to test delayed publication timeline)")
	loop := flag.Bool("loop", true, "Loop the Pippin adventure continuously")
	// Rich traces (candidates/goal/note) are opt-in; the default minimal form is step+choice only.
	richAgent := flag.Bool("rich-agent", false, "Include opt-in agent candidates/goal/note in trace frames")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	meta := mudcast.StreamMeta{
		StreamID:        *streamID,
		Slug:            "pippin",
		Title:           "Pippin attempts to buy bread (again)",
		MUD:             "bakery.example",
		MUDName:         "The Lantern District (scripted demo)",
		Broadcaster:     "scripted-demo",
		BroadcasterType: mudcast.BroadcasterAI,
		Character:       "Pippin",
		Agent: &mudcast.AgentMeta{
			Name:    "Pippin",
			Model:   "scripted",
			Harness: mudcast.AgentHarnessScriptedDemo,
			Goal:    "Buy a loaf of bread at the Midgaard Bakery and return to the Temple Square",
		},
		Capabilities: mudcast.Capabilities{
			VerifiedMUD:   false,
			PrivacyMode:   "none",
			DelayEnforced: *delaySec > 0,
			Profiles:      []string{mudcast.ProfileBasic},
		},
		Retention: mudcast.RetentionPolicy{
			AllowClips: true,
			AllowVOD:   true,
		},
		Term: mudcast.TermConfig{
			Cols:           80,
			Rows:           28,
			SourceEncoding: "utf-8", // script lines are Go string literals
		},
		DelaySec: *delaySec,
	}

	prod, err := mudcast.DialWS(ctx, *ingestURL, meta)
	if err != nil {
		log.Fatalf("dial mudcast hub: %v", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = prod.Close(closeCtx, "stopped")
	}()

	w := prod.Welcome()
	log.Printf("connected to MUDcast hub! stream=%s session=%s effective_delay=%ds", w.StreamID, w.SessionID, w.EffectiveDelay)
	log.Printf("watch at %s", w.WatchURL)

	script := []demoStep{
		{
			delay:  1200 * time.Millisecond,
			room:   map[string]any{"num": 3001, "name": "The Temple of Midgaard", "zone": "Midgaard", "exits": []string{"south", "up"}},
			vitals: map[string]any{"hp": 120, "maxhp": 120, "mana": 85, "maxmana": 100, "mv": 94, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       1,
				Choice:     "look",
				Candidates: []string{"look", "south", "inventory", "score"},
				Goal:       "Orient in Midgaard and locate the bakery",
				Note:       "Starting errand; verify exits and gold before heading to Market Square.",
			},
			lines: []string{
				"\x1b[1;36mThe Temple of Midgaard\x1b[0m\r\n",
				"   You are in the southern end of the temple hall in the Temple of Midgaard.\r\n",
				"The temple has been constructed from giant marble blocks, eternal in\r\n",
				"appearance, and most of the walls are covered by ancient wall paintings.\r\n",
				"\x1b[32m[ Exits: s u ]\x1b[0m\r\n",
				"\x1b[33mA glowing fountain of clear water stands here.\x1b[0m\r\n",
				"\x1b[1;37m<120H 85M 94V>\x1b[0m ",
			},
		},
		{
			delay:  2200 * time.Millisecond,
			room:   map[string]any{"num": 3005, "name": "The Temple Square", "zone": "Midgaard", "exits": []string{"north", "east", "south", "west"}},
			vitals: map[string]any{"hp": 120, "maxhp": 120, "mana": 85, "maxmana": 100, "mv": 92, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       2,
				Choice:     "south",
				Candidates: []string{"south", "up", "drink fountain"},
				Goal:       "Walk to Market Square",
				Note:       "Temple Square leads south directly to Market Square and the bakery.",
			},
			lines: []string{
				"\x1b[1;36mThe Temple Square\x1b[0m\r\n",
				"   You are standing on the temple square. Huge marble steps lead up to the\r\n",
				"temple gate. Just west of here is the entrance to the Clerics' Guild.\r\n",
				"\x1b[32m[ Exits: n e s w ]\x1b[0m\r\n",
				"The Midgaard cityguard stands here, keeping the peace.\r\n",
				"\x1b[1;37m<120H 85M 92V>\x1b[0m ",
			},
		},
		{
			delay:  2400 * time.Millisecond,
			room:   map[string]any{"num": 3014, "name": "Market Square", "zone": "Midgaard", "exits": []string{"north", "east", "south", "west"}},
			vitals: map[string]any{"hp": 120, "maxhp": 120, "mana": 88, "maxmana": 100, "mv": 90, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       3,
				Choice:     "west",
				Candidates: []string{"west", "east", "south", "north"},
				Goal:       "Enter Main Street West toward the Bakery",
				Note:       "Bakery is along Main Street west of Market Square.",
			},
			lines: []string{
				"\x1b[1;36mMarket Square\x1b[0m\r\n",
				"   You are standing on the market square, the famous Square of Midgaard.\r\n",
				"A large, peculiar looking statue is standing in the middle of the square.\r\n",
				"\x1b[32m[ Exits: n e s w ]\x1b[0m\r\n",
				"A stray dog sniffs around the cobblestones.\r\n",
				"\x1b[1;37m<120H 88M 90V>\x1b[0m ",
			},
		},
		{
			delay:  2200 * time.Millisecond,
			room:   map[string]any{"num": 3009, "name": "The Bakery", "zone": "Midgaard", "exits": []string{"south"}},
			vitals: map[string]any{"hp": 120, "maxhp": 120, "mana": 90, "maxmana": 100, "mv": 88, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       4,
				Choice:     "list",
				Candidates: []string{"list", "buy bread", "south"},
				Goal:       "Check bakery prices before buying",
				Note:       "Confirming loaf price and availability.",
			},
			marker: "Arrived at Bakery",
			lines: []string{
				"\x1b[1;36mThe Bakery\x1b[0m\r\n",
				"   You are standing inside the small bakery. A sweet scent of Danish and\r\n",
				"fine bread fills the room. The bread and Danish are arranged in fine order\r\n",
				"on the shelves, and seem to be of the finest quality.\r\n",
				"\x1b[32m[ Exits: s ]\x1b[0m\r\n",
				"The Baker looks at you calmly, wiping flour from his face with one hand.\r\n",
				"\x1b[33m ##   Available   Item                                               Cost\x1b[0m\r\n",
				"-------------------------------------------------------------------------\r\n",
				"  1)  Unlimited   a loaf of bread                                      15\r\n",
				"  2)  Unlimited   a sweet danish pastry                                25\r\n",
				"\x1b[1;37m<120H 90M 88V>\x1b[0m ",
			},
		},
		{
			delay:  2500 * time.Millisecond,
			room:   map[string]any{"num": 3009, "name": "The Bakery", "zone": "Midgaard", "exits": []string{"south"}},
			vitals: map[string]any{"hp": 120, "maxhp": 120, "mana": 92, "maxmana": 100, "mv": 88, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       5,
				Choice:     "buy bread",
				Candidates: []string{"buy bread", "buy pastry", "south"},
				Goal:       "Purchase a loaf of bread",
				Note:       "Bread is 15 coins; executing purchase.",
			},
			lines: []string{
				"\x1b[1;31mThe Baker tells you, 'You don't have enough gold!'\x1b[0m\r\n",
				"\x1b[1;37m<120H 92M 88V>\x1b[0m ",
			},
		},
		{
			delay:  2500 * time.Millisecond,
			room:   map[string]any{"num": 3022, "name": "A Dark Alley", "zone": "Midgaard", "exits": []string{"north", "east"}},
			vitals: map[string]any{"hp": 96, "maxhp": 120, "mana": 92, "maxmana": 100, "mv": 84, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       6,
				Choice:     "kill rat",
				Candidates: []string{"kill rat", "flee", "north"},
				Goal:       "Earn 15 gold coins for bread",
				Note:       "Short on gold! Hunting a sewer rat for quick coin.",
			},
			marker: "Rat skirmish",
			lines: []string{
				"\x1b[1;33mYou slash a giant sewer rat hard!\x1b[0m\r\n",
				"\x1b[31mA giant sewer rat bites you!\x1b[0m\r\n",
				"\x1b[1;32mYou OBLITERATE a giant sewer rat!\x1b[0m\r\n",
				"A giant sewer rat is dead!  R.I.P.\r\n",
				"Your blood freezes as you hear a giant sewer rat's death cry.\r\n",
				"\x1b[1;33mYou get 22 gold coins from the corpse of a giant sewer rat.\x1b[0m\r\n",
				"\x1b[1;37m<96H 92M 84V>\x1b[0m ",
			},
		},
		{
			delay:  2400 * time.Millisecond,
			room:   map[string]any{"num": 3009, "name": "The Bakery", "zone": "Midgaard", "exits": []string{"south"}},
			vitals: map[string]any{"hp": 108, "maxhp": 120, "mana": 96, "maxmana": 100, "mv": 82, "maxmv": 100},
			agent: &mudcast.AgentTracePayload{
				Step:       7,
				Choice:     "buy bread",
				Candidates: []string{"buy bread", "eat bread", "south"},
				Goal:       "Complete bread purchase",
				Note:       "Now holding 22 gold — buying a loaf of bread!",
			},
			marker: "Bread secured!",
			lines: []string{
				"\x1b[1;32mYou now have a loaf of bread.\x1b[0m\r\n",
				"The Baker says, 'Thank you kindly, adventurer!'\r\n",
				"\x1b[1;37m<108H 96M 82V>\x1b[0m ",
			},
		},
	}

	cycle := 0
	for {
		cycle++
		for _, step := range script {
			select {
			case <-ctx.Done():
				return
			case <-time.After(step.delay):
			}

			// Return instead of exiting so the deferred Close still sends the exit frame.
			if step.room != nil {
				if err := prod.EmitGMCP(ctx, "Room.Info", step.room, ""); err != nil {
					log.Printf("emit Room.Info: %v", err)
					return
				}
			}
			if step.vitals != nil {
				if err := prod.EmitGMCP(ctx, "Char.Vitals", step.vitals, ""); err != nil {
					log.Printf("emit Char.Vitals: %v", err)
					return
				}
			}
			if step.agent != nil {
				tr := *step.agent
				tr.Step = (cycle-1)*len(script) + step.agent.Step
				if !*richAgent {
					tr = minimalAgentTrace(tr)
				}
				if err := prod.EmitAgentTrace(ctx, tr, ""); err != nil {
					log.Printf("emit agent trace: %v", err)
					return
				}
			}
			if step.marker != "" {
				_ = prod.EmitMarker(ctx, fmt.Sprintf("%s (run #%d)", step.marker, cycle), "chapter")
			}
			for _, line := range step.lines {
				if err := prod.EmitOutput(ctx, []byte(line), ""); err != nil {
					log.Printf("emit output: %v", err)
					return
				}
			}
		}
		if !*loop {
			break
		}
	}
}
