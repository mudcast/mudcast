package directory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
)

// CrawlAddr returns the plaintext Telnet endpoint to crawl for rec. TLS-only
// records report false: MSSP over TLS is not implemented.
func CrawlAddr(rec MUDRecord) (string, bool) {
	addr := strings.TrimSpace(rec.Telnet)
	if addr == "" || strings.EqualFold(addr, strings.TrimSpace(rec.TelnetTLS)) {
		return "", false
	}
	return addr, true
}

// Telnet & MSSP (Option 70) protocol constants.
const (
	telnetIAC  byte = 255
	telnetDONT byte = 254
	telnetDO   byte = 253
	telnetWONT byte = 252
	telnetWILL byte = 251
	telnetSB   byte = 250
	telnetSE   byte = 240

	teloptMSSP byte = 70

	msspVar byte = 1
	msspVal byte = 2

	// MaxMSSPTimeout is the hard upper bound for a single MSSP crawl.
	MaxMSSPTimeout = 5 * time.Second

	// MaxMSSPBytes is the hard cap (16 KiB) on bytes read during an MSSP crawl.
	MaxMSSPBytes = 16 * 1024
)

var (
	ErrMSSPUnsupported = errors.New("directory: server refused MSSP")
	ErrMSSPTooLarge    = errors.New("directory: MSSP response exceeded 16 KiB limit")
	ErrMSSPNoData      = errors.New("directory: connection closed before MSSP payload arrived")
)

// FetchMSSP connects to a MUD Telnet server at addr, negotiates Telnet Option 70 (MSSP),
// and parses the returned key-value pairs with a strict 5s timeout and 16 KiB read cap.
// Only public destination addresses are dialed.
func FetchMSSP(ctx context.Context, addr string) (map[string]string, error) {
	return fetchMSSP(ctx, addr, net.Dialer{Control: attest.PublicDialControl})
}

func fetchMSSP(ctx context.Context, addr string, dialer net.Dialer) (map[string]string, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, errors.New("directory: empty MSSP address")
	}

	deadline := time.Now().Add(MaxMSSPTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	crawlCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	conn, err := dialer.DialContext(crawlCtx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("directory: dial %s: %w", addr, err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("directory: set deadline: %w", err)
	}

	const (
		stateText = iota
		stateIAC
		stateWill
		stateWont
		stateDo
		stateDont
		stateSBOpt
		stateSBData
		stateSBIAC
	)

	state := stateText
	var sbOpt byte
	var sbBuf []byte
	// Proactively send IAC DO MSSP on connect: some servers (e.g. FluffOS/Discworld,
	// Procedural Realms) do not advertise IAC WILL MSSP first and only emit MSSP
	// in response to a client-initiated IAC DO MSSP, while servers that advertise
	// IAC WILL MSSP first accept the early IAC DO MSSP cleanly.
	if _, err := conn.Write([]byte{telnetIAC, telnetDO, teloptMSSP}); err != nil {
		return nil, fmt.Errorf("directory: send IAC DO MSSP: %w", err)
	}
	sentDoMSSP := true
	totalRead := 0
	buf := make([]byte, 1024)

	for {
		n, readErr := conn.Read(buf)
		if n > 0 {
			totalRead += n
			if totalRead > MaxMSSPBytes {
				return nil, ErrMSSPTooLarge
			}

			for _, b := range buf[:n] {
				switch state {
				case stateText:
					if b == telnetIAC {
						state = stateIAC
					}

				case stateIAC:
					switch b {
					case telnetIAC:
						state = stateText
					case telnetWILL:
						state = stateWill
					case telnetWONT:
						state = stateWont
					case telnetDO:
						state = stateDo
					case telnetDONT:
						state = stateDont
					case telnetSB:
						state = stateSBOpt
					default:
						state = stateText
					}

				case stateWill:
					if b == teloptMSSP {
						if !sentDoMSSP {
							if _, err := conn.Write([]byte{telnetIAC, telnetDO, teloptMSSP}); err != nil {
								return nil, fmt.Errorf("directory: send IAC DO MSSP: %w", err)
							}
							sentDoMSSP = true
						}
					} else {
						// Politely decline unrelated options so the server doesn't stall.
						_, _ = conn.Write([]byte{telnetIAC, telnetDONT, b})
					}
					state = stateText

				case stateWont:
					if b == teloptMSSP {
						return nil, ErrMSSPUnsupported
					}
					state = stateText

				case stateDo:
					_, _ = conn.Write([]byte{telnetIAC, telnetWONT, b})
					state = stateText

				case stateDont:
					state = stateText

				case stateSBOpt:
					sbOpt = b
					sbBuf = sbBuf[:0]
					state = stateSBData

				case stateSBData:
					if b == telnetIAC {
						state = stateSBIAC
					} else if sbOpt == teloptMSSP {
						sbBuf = append(sbBuf, b)
					}

				case stateSBIAC:
					switch b {
					case telnetIAC:
						if sbOpt == teloptMSSP {
							sbBuf = append(sbBuf, telnetIAC)
						}
						state = stateSBData
					case telnetSE:
						if sbOpt == teloptMSSP {
							return parseMSSPPayload(sbBuf), nil
						}
						state = stateText
					default:
						state = stateText
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil, ErrMSSPNoData
			}
			return nil, fmt.Errorf("directory: read MSSP: %w", readErr)
		}
	}
}

// parseMSSPPayload decodes the body of IAC SB 70 ... IAC SE into key/value pairs.
// Multiple MSSP_VAL entries for the same MSSP_VAR are joined with ", ".
func parseMSSPPayload(data []byte) map[string]string {
	out := make(map[string]string)

	const (
		modeNone = iota
		modeVar
		modeVal
	)

	mode := modeNone
	var curKey []byte
	var curVal []byte
	hasVal := false

	flushVal := func() {
		if len(curKey) == 0 || !hasVal {
			return
		}
		k := string(curKey)
		v := string(curVal)
		if existing, ok := out[k]; ok && existing != "" {
			out[k] = existing + ", " + v
		} else {
			out[k] = v
		}
		curVal = curVal[:0]
		hasVal = false
	}

	for _, b := range data {
		switch b {
		case msspVar:
			flushVal()
			curKey = curKey[:0]
			mode = modeVar
		case msspVal:
			flushVal()
			hasVal = true
			mode = modeVal
		default:
			switch mode {
			case modeVar:
				curKey = append(curKey, b)
			case modeVal:
				curVal = append(curVal, b)
			}
		}
	}
	flushVal()
	return out
}

// ParseMSSPPlayers extracts the integer PLAYERS count from an MSSP map, returning 0 if missing or invalid.
func ParseMSSPPlayers(mssp map[string]string) int {
	for k, v := range mssp {
		if strings.EqualFold(k, "PLAYERS") {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err == nil && n >= 0 {
				return n
			}
		}
	}
	return 0
}
