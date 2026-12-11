// Package contract is the wire format shared by central, artist and accounting.
// It is the Go side of what used to be packages/shared/src/contract.ts.
package contract

const (
	// DefaultCatalogPage is the page size of the artist catalog change feed.
	DefaultCatalogPage = 200
	// MaxBatchEvents caps how many play events accounting will accept at once.
	MaxBatchEvents = 1000
)

// BillableThresholdMs is the shorter of 30 seconds and half the track.
//
// The artist server uses it only as a floor for reporting: it stops counting
// once a play clearly qualifies. Accounting applies the rule again and is the
// only authority on whether a play is billable, so the two can never drift
// into paying different amounts.
func BillableThresholdMs(durationMs int64) int64 {
	half := (durationMs + 1) / 2
	if half < 30_000 {
		return half
	}
	return 30_000
}

type NodeStatus string

const (
	NodeOnline  NodeStatus = "online"
	NodeOffline NodeStatus = "offline"
)

// ArtistNode is a registered artist server as central knows it.
type ArtistNode struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	BaseURL    string     `json:"baseUrl"`
	Status     NodeStatus `json:"status"`
	LastSyncAt *int64     `json:"lastSyncAt"`
	LastError  *string    `json:"lastError"`
}

// CatalogTrack is one row of an artist server's change feed.
type CatalogTrack struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	ArtistName string  `json:"artistName"`
	Album      *string `json:"album"`
	DurationMs int64   `json:"durationMs"`
	MediaPath  string  `json:"mediaPath"`
	UpdatedAt  int64   `json:"updatedAt"`
	Deleted    bool    `json:"deleted"`
}

// CatalogPage is a page of the change feed. Cursor is opaque and monotonic.
type CatalogPage struct {
	Tracks  []CatalogTrack `json:"tracks"`
	Cursor  int64          `json:"cursor"`
	HasMore bool           `json:"hasMore"`
}

// TrackResult is a search hit resolved into something the fan app can play.
type TrackResult struct {
	ID         string  `json:"id"`
	NodeID     string  `json:"nodeId"`
	NodeName   string  `json:"nodeName"`
	Title      string  `json:"title"`
	ArtistName string  `json:"artistName"`
	Album      *string `json:"album"`
	DurationMs int64   `json:"durationMs"`
	StreamURL  string  `json:"streamUrl"`
	Available  bool    `json:"available"`
}

// PlayEvent is a play the artist server observed and reports for accounting.
// ID is the idempotency key: resending it must never double-count.
type PlayEvent struct {
	ID                 string `json:"id"`
	TrackID            string `json:"trackId"`
	SessionID          string `json:"sessionId"`
	ListenerHash       string `json:"listenerHash"`
	StartedAt          int64  `json:"startedAt"`
	MsPlayed           int64  `json:"msPlayed"`
	ReportedDurationMs int64  `json:"reportedDurationMs"`
}

type PlayBatch struct {
	BatchID  string      `json:"batchId"`
	ServerID string      `json:"serverId"`
	Events   []PlayEvent `json:"events"`
}

type RejectedEvent struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type BatchReceipt struct {
	Accepted   int             `json:"accepted"`
	Duplicates int             `json:"duplicates"`
	Rejected   []RejectedEvent `json:"rejected"`
}

type StatementLine struct {
	TrackID       string  `json:"trackId"`
	Title         *string `json:"title"`
	Plays         int64   `json:"plays"`
	TotalMsPlayed int64   `json:"totalMsPlayed"`
	AmountMicros  int64   `json:"amountMicros"`
}

type Statement struct {
	ServerID    string          `json:"serverId"`
	Period      string          `json:"period"`
	Lines       []StatementLine `json:"lines"`
	TotalPlays  int64           `json:"totalPlays"`
	TotalMicros int64           `json:"totalMicros"`
}
