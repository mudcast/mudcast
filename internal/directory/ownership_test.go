package directory

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mudcast/mudcast/internal/attest"
)

func TestSlugAndDomainOwnership(t *testing.T) {
	s, err := OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.UpsertMUD(MUDRecord{Slug: "mud", Domain: "d" + strconv.Itoa(i) + ".org", Name: "n"}) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("wins = %d", wins.Load())
	}
	owner, _, _ := s.GetMUD("mud")
	if err := s.UpsertMUD(MUDRecord{Slug: "mud", Domain: "evil.org"}); !errors.Is(err, ErrSlugOwned) {
		t.Fatalf("takeover: %v", err)
	}
	if err := s.UpsertMUD(MUDRecord{Slug: "other", Domain: owner.Domain}); !errors.Is(err, ErrDomainBound) {
		t.Fatalf("second slug: %v", err)
	}
	if got, _, _ := s.GetMUD("mud"); got.Domain != owner.Domain || got.Name != "n" {
		t.Fatalf("listing changed: %+v", got)
	}
	owner.Name = "renamed"
	if err := s.UpsertMUD(owner); err != nil {
		t.Fatalf("refresh: %v", err)
	}
}

func TestCrawlDestinations(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := FetchMSSP(context.Background(), ln.Addr().String()); !errors.Is(err, attest.ErrNonPublicAddress) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := CrawlAddr(MUDRecord{TelnetTLS: "a.org:7778"}); ok {
		t.Fatal("TLS-only record must be skipped")
	}
	if addr, ok := CrawlAddr(MUDRecord{Telnet: "a.org:4000", TelnetTLS: "a.org:7778"}); !ok || addr != "a.org:4000" {
		t.Fatalf("addr = %q %v", addr, ok)
	}
}
