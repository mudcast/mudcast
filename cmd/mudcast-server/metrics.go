package main

import (
	"io/fs"
	"path/filepath"

	"github.com/mudcast/mudcast/internal/hub"
)

// operatorMetrics is the JSON snapshot served by GET /debug/metrics on the
// private operator socket only — never on the public mux. Every field is
// something this process can state truthfully from the hub's public surface
// or its own gates and files:
//
//   - webhookStats: the hub dispatcher's delivery accounting, verbatim.
//   - droppedFrames: per-stream refused-frame counts for currently public
//     streams (Streams() excludes streams still inside their delay and
//     ended ones, so this is a gauge over live public streams, not a
//     lifetime total).
//   - clips: files and bytes retained under <data-dir>/clips (saved .mcast
//     media plus cached preview cards).
//   - disk: free/total bytes on the data filesystem, omitted where statfs
//     is unsupported.
//   - clipSaveRefusals: saves this process's -clip-saves gate has refused.
//
// Publish lag, viewer resyncs, admission refusals by cause and in-memory
// ring bytes are hub-internal and are not approximated here; they need hub
// instrumentation (see REPORT.md).
type operatorMetrics struct {
	ReadOnly         bool              `json:"read_only"`
	ClipSaves        bool              `json:"clip_saves"`
	ClipSaveRefusals uint64            `json:"clip_save_refusals"`
	Streams          int               `json:"streams"`
	Viewers          int               `json:"viewers"`
	DroppedFrames    map[string]uint64 `json:"dropped_frames"`
	Webhooks         webhookCounts     `json:"webhooks"`
	Clips            clipsUsage        `json:"clips"`
	Disk             *diskUsage        `json:"disk,omitempty"`
}

type webhookCounts struct {
	Delivered        uint64 `json:"delivered"`
	FailedTransport  uint64 `json:"failed_transport"`
	FailedStatus     uint64 `json:"failed_status"`
	DroppedQueueFull uint64 `json:"dropped_queue_full"`
	Expired          uint64 `json:"expired"`
	Skipped          uint64 `json:"skipped"`
}

type clipsUsage struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type diskUsage struct {
	FreeBytes  int64 `json:"free_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

func operatorSnapshot(h *hub.Hub, dataDir string, counters *serverCounters, readOnly, clipSaves bool) operatorMetrics {
	m := operatorMetrics{
		ReadOnly:      readOnly,
		ClipSaves:     clipSaves,
		DroppedFrames: map[string]uint64{},
		Clips:         clipsDirUsage(filepath.Join(dataDir, "clips")),
	}
	if counters != nil {
		m.ClipSaveRefusals = counters.clipSaveRefusals.Load()
	}
	if h != nil {
		ws := h.WebhookStats()
		m.Webhooks = webhookCounts{
			Delivered:        ws.Delivered,
			FailedTransport:  ws.FailedTransport,
			FailedStatus:     ws.FailedStatus,
			DroppedQueueFull: ws.DroppedQueueFull,
			Expired:          ws.Expired,
			Skipped:          ws.Skipped,
		}
		for _, s := range h.Streams() {
			m.Streams++
			m.Viewers += s.ViewerCount
			// The stream may end between Streams() and here; skip it
			// rather than failing the whole snapshot.
			if dropped, err := h.DroppedFrames(s.StreamID); err == nil {
				m.DroppedFrames[s.StreamID] = dropped
			}
		}
	}
	if free, total, ok := diskAvailableBytes(dataDir); ok {
		m.Disk = &diskUsage{FreeBytes: free, TotalBytes: total}
	}
	return m
}

// clipsDirUsage sums regular files under dir. A missing directory is zero
// usage (a fresh hub has saved nothing yet), not an error.
func clipsDirUsage(dir string) clipsUsage {
	var usage clipsUsage
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		usage.Files++
		usage.Bytes += info.Size()
		return nil
	})
	return usage
}
