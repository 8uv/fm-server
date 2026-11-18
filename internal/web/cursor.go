package web

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cursor marks a position in a user's history: "everything strictly older than this".
// It is (listened_at, id), not just a timestamp, because several scrobbles can share a
// timestamp and the id breaks the tie deterministically.
type Cursor struct {
	ListenedAt time.Time
	ID         int64
}

// String encodes the cursor for a URL query: "<unix microseconds>-<id>".
// Microseconds, not seconds, because that is Postgres's timestamptz precision; a
// coarser cursor would skip or repeat rows at page boundaries.
func (c Cursor) String() string {
	return fmt.Sprintf("%d-%d", c.ListenedAt.UnixMicro(), c.ID)
}

var errBadCursor = errors.New("invalid cursor")

// ParseCursor is the inverse of Cursor.String. Cursors come from the URL, so they are
// untrusted input.
func ParseCursor(s string) (Cursor, error) {
	micros, id, ok := strings.Cut(s, "-")
	if !ok {
		return Cursor{}, errBadCursor
	}
	m, err := strconv.ParseInt(micros, 10, 64)
	if err != nil || m <= 0 {
		return Cursor{}, errBadCursor
	}
	i, err := strconv.ParseInt(id, 10, 64)
	if err != nil || i <= 0 {
		return Cursor{}, errBadCursor
	}
	return Cursor{ListenedAt: time.UnixMicro(m).UTC(), ID: i}, nil
}
