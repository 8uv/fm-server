package scrobble

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxBodyBytes     = 10 << 20
	MaxImportListens = 2500
	MaxFieldLen      = 500
	MaxDuration      = 24 * time.Hour
	MaxFuture = 2 * time.Hour
)

var earliestListen = time.Date(2002, 1, 1, 0, 0, 0, 0, time.UTC)

const (
	TypeSingle = "single"
	TypeImport = "import"
	TypePlayingNow = "playing_now"
)

type ValidationError struct{ Msg string }
func (e *ValidationError) Error() string { return e.Msg }

func invalid(f string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(f, args...)}
}

type submitRequest struct {
	ListenType string `json:"listen_type"`
	Payload []listen `json:"payload"`
}

type listen struct {
	ListenedAt *int64 `json:"listened_at"`
	TrackMetadata trackMetadata `json:"track_metadata"`
}

type trackMetadata struct {
	ArtistName     string         `json:"artist_name"`
	TrackName      string         `json:"track_name"`
	ReleaseName    string         `json:"release_name"`
	AdditionalInfo additionalInfo `json:"additional_info"`
}

type additionalInfo struct {
	DurationMS int64 `json:"duration_ms"`
	Duration   int64 `json:"duration"` // seconds
}

// Scrobble is a validated, normalised listen ready to store.
type Scrobble struct {
	ArtistName  string
	TrackName   string
	ReleaseName string
	Duration    time.Duration
	ListenedAt  time.Time
}

// Submission is the result of parsing one request body.
type Submission struct {
	Type      string
	Scrobbles []Scrobble // empty for playing_now
}

func Parse(r io.Reader, now time.Time) (*Submission, error) {
	var req submitRequest
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return nil, err
		}
		return nil, invalid("invalid JSON: %v", err)
	}

	switch req.ListenType {
	case TypeSingle:
		if len(req.Payload) != 1 {
			return nil, invalid("listen_type %q requires exactly one item in payload", TypeSingle)
		}
	case TypeImport:
		if len(req.Payload) == 0 {
			return nil, invalid("payload must not be empty")
		}
		if len(req.Payload) > MaxImportListens {
			return nil, invalid("payload has %d items; the maximum is %d", len(req.Payload), MaxImportListens)
		}
	case TypePlayingNow:
		if len(req.Payload) != 1 {
			return nil, invalid("listen_type %q requires exactly one item in payload", TypePlayingNow)
		}
		// Validated but not stored yet (now playing is a later phase).
		if _, err := normalise(req.Payload[0], now, false); err != nil {
			return nil, err
		}
		return &Submission{Type: TypePlayingNow}, nil
	default:
		return nil, invalid("unknown listen_type %q", req.ListenType)
	}

	out := make([]Scrobble, 0, len(req.Payload))
	for i, l := range req.Payload {
		s, err := normalise(l, now, true)
		if err != nil {
			return nil, invalid("payload[%d]: %v", i, err)
		}
		out = append(out, *s)
	}
	return &Submission{Type: req.ListenType, Scrobbles: out}, nil
}

func normalise(l listen, now time.Time, needTimestamp bool) (*Scrobble, error) {
	artist := strings.TrimSpace(l.TrackMetadata.ArtistName)
	track := strings.TrimSpace(l.TrackMetadata.TrackName)
	release := strings.TrimSpace(l.TrackMetadata.ReleaseName)

	if artist == "" {
		return nil, errors.New("track_metadata.artist_name is required")
	}
	if track == "" {
		return nil, errors.New("track_metadata.track_name is required")
	}
	for name, v := range map[string]string{"artist_name": artist, "track_name": track, "release_name": release} {
		if utf8.RuneCountInString(v) > MaxFieldLen {
			return nil, fmt.Errorf("%s is longer than %d characters", name, MaxFieldLen)
		}
		if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("%s contains invalid characters", name)
		}
	}

	var at time.Time
	if needTimestamp {
		if l.ListenedAt == nil {
			return nil, errors.New("listened_at is required")
		}
		at = time.Unix(*l.ListenedAt, 0).UTC()
		if at.Before(earliestListen) {
			return nil, errors.New("listened_at is too far in the past")
		}
		if at.After(now.Add(MaxFuture)) {
			return nil, errors.New("listened_at is in the future")
		}
	}

	dur := time.Duration(l.TrackMetadata.AdditionalInfo.DurationMS) * time.Millisecond
	if dur == 0 {
		dur = time.Duration(l.TrackMetadata.AdditionalInfo.Duration) * time.Second
	}
	if dur < 0 || dur > MaxDuration {
		dur = 0 // bad metadata shouldn't reject an otherwise good listen
	}

	return &Scrobble{
		ArtistName:  artist,
		TrackName:   track,
		ReleaseName: release,
		Duration:    dur,
		ListenedAt:  at,
	}, nil
}

