package shared

import (
	"bytes"
	"container/list"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
)

const execStderrTruncatedSuffix = "\n... (truncated)"

// SanitizedExecEnvironment returns os.Environ() with ASC credential variables
// (and any caller-specified extra keys such as a webhook HMAC secret env var)
// removed, while preserving non-credential operator environment variables.
func SanitizedExecEnvironment(extraStripKeys ...string) []string {
	return filterExecEnvironment(os.Environ(), runtime.GOOS == "windows", extraStripKeys...)
}

func filterExecEnvironment(environ []string, caseInsensitive bool, extraStripKeys ...string) []string {
	extra := make(map[string]struct{}, len(extraStripKeys))
	for _, key := range extraStripKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if caseInsensitive {
			trimmed = strings.ToUpper(trimmed)
		}
		extra[trimmed] = struct{}{}
	}

	filtered := make([]string, 0, len(environ))
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if isSensitiveExecEnvKey(key, caseInsensitive, extra) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func isSensitiveExecEnvKey(key string, caseInsensitive bool, extra map[string]struct{}) bool {
	if credentialenv.IsSensitive(key) {
		return true
	}
	lookup := key
	if caseInsensitive {
		lookup = strings.ToUpper(key)
	}
	_, stripExtra := extra[lookup]
	return stripExtra
}

// LimitedOutputBuffer captures up to limit bytes and notes truncation cleanly.
type LimitedOutputBuffer struct {
	limit     int
	buf       bytes.Buffer
	truncated bool
}

// NewLimitedOutputBuffer creates a bounded io.Writer capping captured bytes at limit.
func NewLimitedOutputBuffer(limit int) *LimitedOutputBuffer {
	if limit < 0 {
		limit = 0
	}
	return &LimitedOutputBuffer{limit: limit}
}

func (b *LimitedOutputBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if b.limit > 0 && b.buf.Len() < b.limit {
		remaining := b.limit - b.buf.Len()
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			b.buf.Write(p)
		}
	} else if total > 0 {
		b.truncated = true
	}
	return total, nil
}

func (b *LimitedOutputBuffer) String() string {
	text := strings.TrimSpace(b.buf.String())
	if b.truncated && text != "" {
		return text + execStderrTruncatedSuffix
	}
	return text
}

// RecentIDSet tracks a bounded LRU set of seen delivery IDs.
// Its zero value is ready for concurrent use.
type RecentIDSet struct {
	mu    sync.Mutex
	ids   map[string]*list.Element
	order *list.List
}

// Reserve records id unless it is already present in the bounded LRU. If
// onAccept is non-nil and id is new, Reserve commits id only when onAccept
// returns true.
func (s *RecentIDSet) Reserve(id string, limit int, onAccept func() bool) (reserved, duplicate bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = make(map[string]*list.Element)
		s.order = list.New()
	}
	if elem, ok := s.ids[id]; ok {
		s.order.MoveToFront(elem)
		return false, true
	}
	if onAccept != nil && !onAccept() {
		return false, false
	}
	s.ids[id] = s.order.PushFront(id)
	if limit > 0 {
		for s.order.Len() > limit {
			oldest := s.order.Back()
			s.order.Remove(oldest)
			delete(s.ids, oldest.Value.(string))
		}
	}
	return true, false
}

// Contains reports whether id is in the set, and keeps it there longer if so.
func (s *RecentIDSet) Contains(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.ids[id]
	if ok {
		s.order.MoveToFront(elem)
	}
	return ok
}

// Forget deletes id from the set so a redelivery of a failed event can run again.
func (s *RecentIDSet) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.ids[id]; ok {
		s.order.Remove(elem)
		delete(s.ids, id)
	}
}
