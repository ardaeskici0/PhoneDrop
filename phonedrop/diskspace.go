package main

// Free-space floor: PhoneDrop never lets an upload fill the PC's disk. It checks the
// announced size before accepting an upload and re-checks every 16 MB while writing
// (which also covers uploads whose size isn't announced).

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"
)

var (
	minFreeBytes    int64 = 1 << 30   // always leave at least 1 GB free
	spaceCheckEvery int64 = 16 << 20  // re-check while writing
	freeSpaceFn           = freeSpace // replaced in tests
)

var errNoSpace = errors.New("not enough free space")

// spaceOK reports whether `need` more bytes still leave the floor free. If the free
// space can't be read (unusual), uploads are allowed rather than blocked.
func spaceOK(need int64) (bool, int64) {
	free, err := freeSpaceFn(shareDir())
	if err != nil {
		return true, -1
	}
	return free-need >= minFreeBytes, free
}

// Uploads that run at the same time must not all count on the same free space, so each one
// claims what it announced until it has written it.
var (
	claimsMu sync.Mutex
	claimed  int64
)

type claim struct{ left int64 }

func reserved() int64 {
	claimsMu.Lock()
	defer claimsMu.Unlock()
	return claimed
}

// claimSpace returns nil if `need` bytes don't fit next to the uploads already running.
func claimSpace(need int64) (*claim, int64) {
	claimsMu.Lock()
	defer claimsMu.Unlock()
	need = max(need, 0)
	free, err := freeSpaceFn(shareDir())
	if err != nil {
		return &claim{}, -1 // can't tell how much is free, so there is nothing to divide up
	}
	if need > free-claimed-minFreeBytes {
		return nil, max(free-claimed, 0)
	}
	claimed += need
	return &claim{need}, free
}

func (c *claim) wrote(n int64) {
	if c == nil {
		return
	}
	claimsMu.Lock()
	defer claimsMu.Unlock()
	n = min(n, c.left)
	c.left -= n
	claimed -= n
}

func (c *claim) release() { c.wrote(math.MaxInt64) }

// others is what the other running uploads still need.
func (c *claim) others() int64 {
	claimsMu.Lock()
	defer claimsMu.Unlock()
	if c == nil {
		return claimed
	}
	return claimed - c.left
}

func noSpaceMessage(free int64) string {
	return fmt.Sprintf("Not enough free space on the PC (%s free).", humanBytes(free))
}

func humanBytes(b int64) string {
	if b < 0 {
		return "unknown"
	}
	const g, m = 1 << 30, 1 << 20
	if b >= g {
		return fmt.Sprintf("%.1f GB", float64(b)/g)
	}
	return fmt.Sprintf("%d MB", b/m)
}

// spaceWriter fails the copy as soon as free space drops to the floor. It remembers its own
// error, so a full or failing disk can be told apart from a dropped connection.
type spaceWriter struct {
	w         io.Writer
	room      *claim
	sinceLast int64
	err       error
}

func (s *spaceWriter) Write(p []byte) (int, error) {
	s.sinceLast += int64(len(p))
	if s.sinceLast >= spaceCheckEvery {
		s.sinceLast = 0
		if ok, _ := spaceOK(int64(len(p)) + s.room.others()); !ok {
			s.err = errNoSpace
			return 0, errNoSpace
		}
	}
	n, err := s.w.Write(p)
	s.room.wrote(int64(n))
	if err != nil {
		s.err = err
	}
	return n, err
}

// saveFailed answers a request whose file couldn't be written. The details name folders on the
// PC, so only the PC gets them.
func saveFailed(w http.ResponseWriter, r *http.Request, ask string, err error) {
	ok, free := spaceOK(0)
	switch {
	case errors.Is(err, errNoSpace) || !ok:
		refuse(w, ask, http.StatusInsufficientStorage, noSpaceMessage(free))
	case isLocal(r):
		refuse(w, ask, http.StatusInternalServerError, "cannot save: "+err.Error())
	default:
		refuse(w, ask, http.StatusInternalServerError, "the PC cannot save files in its PhoneDrop folder")
	}
}

// refuse answers an upload and remembers the answer. When the PC stops a big file half-way, the
// phone is still sending and usually only sees the connection break, so it asks what happened
// (GET /api/upload/status).
func refuse(w http.ResponseWriter, ask string, code int, msg string) {
	if validRID(ask) {
		slotsMu.Lock()
		s := slotFor(ask)
		s.refused, s.why = code, msg
		slotsMu.Unlock()
	}
	http.Error(w, msg, code)
}

// GET /api/space — lets the phone app and page warn before sending.
func handleSpace(w http.ResponseWriter, r *http.Request) {
	free, err := freeSpaceFn(shareDir())
	if err != nil {
		free = -1
	}
	writeJSON(w, map[string]int64{"free": free, "floor": minFreeBytes})
}
