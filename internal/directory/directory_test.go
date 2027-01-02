package directory

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestFileStore_AtomicPersistenceAndCRUD(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "directory.json")

	s, err := OpenFileStore(storePath)
	if err != nil {
		t.Fatalf("OpenFileStore failed: %v", err)
	}

	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)

	dp := MUDRecord{
		Slug:            "darkpawns",
		Domain:          "darkpawns.org",
		Name:            "Dark Pawns",
		PlayURL:         "https://darkpawns.org/play",
		LiveURL:         "https://darkpawns.org/live",
		TelnetTLS:       "darkpawns.org:7778",
		Telnet:          "darkpawns.org:7777",
		MudletPackage:   "https://darkpawns.org/download/darkpawns.mpackage",
		Verified:        true,
		SupportsMUDcast: true,
		MinDelaySec:     90,
		MSSP:            map[string]string{"NAME": "Dark Pawns", "PLAYERS": "12"},
		PlayersOnline:   12,
		LastCrawled:     now,
		UpdatedAt:       now,
	}
	other := MUDRecord{
		Slug:            "aardwolf",
		Domain:          "aardwolf.com",
		Name:            "Aardwolf",
		Telnet:          "aardmud.org:4000",
		Verified:        false,
		SupportsMUDcast: false,
		PlayersOnline:   200,
		UpdatedAt:       now,
	}

	if err := s.UpsertMUD(dp); err != nil {
		t.Fatalf("UpsertMUD(dp) failed: %v", err)
	}
	if err := s.UpsertMUD(other); err != nil {
		t.Fatalf("UpsertMUD(other) failed: %v", err)
	}

	// Written records start pending: absent from the default (public) listing
	// until an operator lists them, present with IncludeUnlisted.
	if pub, err := s.ListMUDs(MUDFilter{}); err != nil || len(pub) != 0 {
		t.Fatalf("ListMUDs public before review: %+v err=%v", pub, err)
	}
	// Verify filters and sorting
	all, err := s.ListMUDs(MUDFilter{IncludeUnlisted: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("ListMUDs all: len=%d err=%v", len(all), err)
	}
	if all[0].Slug != "aardwolf" || all[1].Slug != "darkpawns" {
		t.Fatalf("expected sort by Name asc (Aardwolf before Dark Pawns), got %q then %q", all[0].Slug, all[1].Slug)
	}
	if all[0].Status != StatusPending || all[1].Status != StatusPending {
		t.Fatalf("new records not pending: %+v", all)
	}
	for _, slug := range []string{"darkpawns", "aardwolf"} {
		if _, err := s.ReviewMUD(slug, StatusListed, "tester", now); err != nil {
			t.Fatalf("ReviewMUD(%s): %v", slug, err)
		}
	}
	if pub, err := s.ListMUDs(MUDFilter{}); err != nil || len(pub) != 2 {
		t.Fatalf("ListMUDs public after review: %+v err=%v", pub, err)
	}

	verified, err := s.ListMUDs(MUDFilter{VerifiedOnly: true})
	if err != nil || len(verified) != 1 || verified[0].Slug != "darkpawns" {
		t.Fatalf("ListMUDs verified: %+v err=%v", verified, err)
	}

	supported, err := s.ListMUDs(MUDFilter{SupportsMUDcastOnly: true})
	if err != nil || len(supported) != 1 || supported[0].Slug != "darkpawns" {
		t.Fatalf("ListMUDs supports_mudcast: %+v err=%v", supported, err)
	}

	queried, err := s.ListMUDs(MUDFilter{Query: "PAWN"})
	if err != nil || len(queried) != 1 || queried[0].Slug != "darkpawns" {
		t.Fatalf("ListMUDs query: %+v err=%v", queried, err)
	}

	// Mutating returned MSSP map must not corrupt store
	queried[0].MSSP["PLAYERS"] = "9999"
	gotDP, ok, err := s.GetMUD("darkpawns")
	if err != nil || !ok || gotDP.MSSP["PLAYERS"] != "12" {
		t.Fatalf("MSSP mutation leaked into store: %+v", gotDP.MSSP)
	}

	// Clips
	clips := []ClipRecord{
		{
			ClipID:          "clip-1",
			StreamID:        "stream-a",
			MUD:             "darkpawns",
			Broadcaster:     "pippin",
			BroadcasterType: "ai",
			Character:       "Pippin",
			Title:           "Buying bread in Midgaard",
			DurationMS:      45000,
			FrameCount:      120,
			FilePath:        "/data/clips/clip-1.mcast",
			CreatedAt:       now.Add(-2 * time.Hour),
		},
		{
			ClipID:          "clip-2",
			StreamID:        "stream-b",
			MUD:             "darkpawns",
			Broadcaster:     "zach",
			BroadcasterType: "human",
			Character:       "Arcanis",
			Title:           "Underdark boss pull",
			DurationMS:      60000,
			FrameCount:      340,
			FilePath:        "/data/clips/clip-2.mcast",
			CreatedAt:       now.Add(-1 * time.Hour),
		},
		{
			ClipID:          "clip-3",
			StreamID:        "stream-c",
			MUD:             "aardwolf",
			Broadcaster:     "guest",
			BroadcasterType: "human",
			Title:           "Quest run",
			DurationMS:      30000,
			FrameCount:      80,
			FilePath:        "/data/clips/clip-3.mcast",
			CreatedAt:       now,
		},
	}
	for _, c := range clips {
		if err := s.SaveClip(c); err != nil {
			t.Fatalf("SaveClip(%s) failed: %v", c.ClipID, err)
		}
	}

	// Reload from disk to prove atomic persistence
	reloaded, err := OpenFileStore(storePath)
	if err != nil {
		t.Fatalf("reload OpenFileStore failed: %v", err)
	}

	reloadedDP, ok, err := reloaded.GetMUD("darkpawns")
	if err != nil || !ok || reloadedDP.Name != "Dark Pawns" || reloadedDP.PlayersOnline != 12 || reloadedDP.Status != StatusListed || reloadedDP.ReviewedBy != "tester" {
		t.Fatalf("reloaded MUD mismatch: ok=%v err=%v rec=%+v", ok, err, reloadedDP)
	}

	// ListClips newest-first + limit + mud filter
	top2, err := reloaded.ListClips("", 2)
	if err != nil || len(top2) != 2 {
		t.Fatalf("ListClips top2: len=%d err=%v", len(top2), err)
	}
	if top2[0].ClipID != "clip-3" || top2[1].ClipID != "clip-2" {
		t.Fatalf("expected newest-first clip-3, clip-2; got %q, %q", top2[0].ClipID, top2[1].ClipID)
	}

	dpClips, err := reloaded.ListClips("darkpawns", 10)
	if err != nil || len(dpClips) != 2 {
		t.Fatalf("ListClips(darkpawns): len=%d err=%v", len(dpClips), err)
	}
	if dpClips[0].ClipID != "clip-2" || dpClips[1].ClipID != "clip-1" {
		t.Fatalf("unexpected darkpawns clips order: %+v", dpClips)
	}

	gotClip, ok, err := reloaded.GetClip("clip-2")
	if err != nil || !ok || gotClip.Title != "Underdark boss pull" {
		t.Fatalf("GetClip(clip-2): ok=%v err=%v rec=%+v", ok, err, gotClip)
	}

	// Verify no stray temp files left behind
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "directory.json" {
		t.Fatalf("expected only directory.json in dir, got %d entries", len(entries))
	}
}

func TestFileStore_ConcurrentAccess(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "concurrent.json")
	s, err := OpenFileStore(storePath)
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := range 5 {
				_ = s.UpsertMUD(MUDRecord{
					Slug:          "mud",
					Name:          "Concurrent MUD",
					PlayersOnline: idx*10 + j,
				})
				_, _ = s.ListMUDs(MUDFilter{})
			}
		}(i)
	}
	wg.Wait()
}

func buildMSSPSubneg(pairs [][2]string) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{telnetIAC, telnetSB, teloptMSSP})
	for _, p := range pairs {
		buf.WriteByte(msspVar)
		buf.WriteString(p[0])
		buf.WriteByte(msspVal)
		for i := 0; i < len(p[1]); i++ {
			b := p[1][i]
			if b == telnetIAC {
				buf.WriteByte(telnetIAC)
			}
			buf.WriteByte(b)
		}
	}
	buf.Write([]byte{telnetIAC, telnetSE})
	return buf.Bytes()
}

func TestFetchMSSP_Success(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

		// Send banner + IAC WILL MSSP
		_, _ = conn.Write([]byte("Welcome to Dark Pawns!\r\n"))
		_, _ = conn.Write([]byte{telnetIAC, telnetWILL, teloptMSSP})

		// Expect IAC DO MSSP from client
		reply := make([]byte, 3)
		if _, err := conn.Read(reply); err != nil {
			serverErr <- err
			return
		}
		if !bytes.Equal(reply, []byte{telnetIAC, telnetDO, teloptMSSP}) {
			serverErr <- errors.New("client did not send IAC DO MSSP")
			return
		}

		// Send MSSP subnegotiation including multi-value field
		var payload bytes.Buffer
		payload.Write([]byte{telnetIAC, telnetSB, teloptMSSP})
		payload.WriteByte(msspVar)
		payload.WriteString("NAME")
		payload.WriteByte(msspVal)
		payload.WriteString("Dark Pawns")
		payload.WriteByte(msspVar)
		payload.WriteString("PLAYERS")
		payload.WriteByte(msspVal)
		payload.WriteString("17")
		payload.WriteByte(msspVar)
		payload.WriteString("GENRE")
		payload.WriteByte(msspVal)
		payload.WriteString("Fantasy")
		payload.WriteByte(msspVal)
		payload.WriteString("Classic")
		payload.Write([]byte{telnetIAC, telnetSE})

		_, err = conn.Write(payload.Bytes())
		serverErr <- err
	}()

	got, err := fetchMSSP(context.Background(), ln.Addr().String(), net.Dialer{})
	if err != nil {
		t.Fatalf("FetchMSSP failed: %v", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("mock MSSP server error: %v", err)
	}

	if got["NAME"] != "Dark Pawns" {
		t.Fatalf("NAME = %q, want Dark Pawns", got["NAME"])
	}
	if ParseMSSPPlayers(got) != 17 {
		t.Fatalf("ParseMSSPPlayers = %d, want 17", ParseMSSPPlayers(got))
	}
	if got["GENRE"] != "Fantasy, Classic" {
		t.Fatalf("GENRE = %q, want Fantasy, Classic", got["GENRE"])
	}
}

func TestFetchMSSP_Refused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte{telnetIAC, telnetWONT, teloptMSSP})
	}()

	_, err = fetchMSSP(context.Background(), ln.Addr().String(), net.Dialer{})
	if !errors.Is(err, ErrMSSPUnsupported) {
		t.Fatalf("expected ErrMSSPUnsupported, got: %v", err)
	}
}

func TestFetchMSSP_Oversized(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write(bytes.Repeat([]byte("X"), MaxMSSPBytes+2048))
	}()

	_, err = fetchMSSP(context.Background(), ln.Addr().String(), net.Dialer{})
	if !errors.Is(err, ErrMSSPTooLarge) {
		t.Fatalf("expected ErrMSSPTooLarge, got: %v", err)
	}
}

func TestParseMSSPPayload_Helper(t *testing.T) {
	raw := buildMSSPSubneg([][2]string{
		{"CODEBASE", "CircleMUD 3.0"},
		{"UPTIME", "1700000000"},
	})
	// Strip IAC SB 70 and IAC SE
	inner := raw[3 : len(raw)-2]
	parsed := parseMSSPPayload(inner)
	if parsed["CODEBASE"] != "CircleMUD 3.0" || parsed["UPTIME"] != "1700000000" {
		t.Fatalf("unexpected parsed map: %+v", parsed)
	}
}

func TestFetchMSSP_ProactiveClientDO(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// Simulates servers like Discworld (FluffOS) and Procedural Realms that do NOT
	// advertise IAC WILL MSSP proactively and only respond after client sends IAC DO MSSP.
	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

		// Server sends only unrelated option (e.g. DO TTYPE), NOT WILL MSSP.
		_, _ = conn.Write([]byte{telnetIAC, telnetDO, 24})

		reply := make([]byte, 3)
		if _, err := conn.Read(reply); err != nil {
			serverErr <- err
			return
		}
		if !bytes.Equal(reply, []byte{telnetIAC, telnetDO, teloptMSSP}) {
			serverErr <- errors.New("expected proactive IAC DO MSSP from client")
			return
		}

		// Now respond with WILL MSSP + SB MSSP payload.
		_, _ = conn.Write([]byte{telnetIAC, telnetWILL, teloptMSSP})
		_, err = conn.Write(buildMSSPSubneg([][2]string{
			{"NAME", "Discworld"},
			{"PLAYERS", "84"},
			{"CODEBASE", "FluffOS"},
		}))
		serverErr <- err
	}()

	got, err := fetchMSSP(context.Background(), ln.Addr().String(), net.Dialer{})
	if err != nil {
		t.Fatalf("FetchMSSP failed: %v", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("mock server error: %v", err)
	}
	if got["NAME"] != "Discworld" || ParseMSSPPlayers(got) != 84 || got["CODEBASE"] != "FluffOS" {
		t.Fatalf("unexpected MSSP fields: %+v", got)
	}
}
