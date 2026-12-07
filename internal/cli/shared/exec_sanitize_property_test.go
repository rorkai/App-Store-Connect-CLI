package shared

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
)

func TestFilterExecEnvironmentProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(11, 22))
	sensitivePool := []string{
		"ASC_KEY_ID", "asc_key_id", "ASC_PRIVATE_KEY_B64", "ASC_WEB_SESSION",
		"ASC_S3_SECRET_ACCESS_KEY", "CLOUDKIT_MANAGEMENT_TOKEN", "ASC_SLACK_WEBHOOK",
	}
	benignPool := []string{
		"PATH", "HOME", "LANG", "ASC_OUTPUT", "ASC_PROFILE", "CI", "CUSTOM_FLAG",
	}
	extraPool := []string{"MY_HMAC_SECRET", "WEBHOOK_TOKEN"}

	for _, caseInsensitive := range []bool{false, true} {
		for range 100 {
			var env []string
			var wantBenign []string
			extra := []string{extraPool[rng.IntN(len(extraPool))]}
			extraSet := map[string]struct{}{}
			for _, k := range extra {
				if caseInsensitive {
					extraSet[strings.ToUpper(k)] = struct{}{}
				} else {
					extraSet[k] = struct{}{}
				}
			}

			n := rng.IntN(20)
			for range n {
				switch rng.IntN(4) {
				case 0:
					k := sensitivePool[rng.IntN(len(sensitivePool))]
					env = append(env, k+"=secret")
				case 1:
					k := extra[0]
					if caseInsensitive && rng.IntN(2) == 0 {
						k = strings.ToLower(k)
					}
					env = append(env, k+"=hmac")
				case 2:
					env = append(env, "MALFORMED_ENTRY_WITHOUT_EQUALS")
				case 3:
					k := benignPool[rng.IntN(len(benignPool))]
					entry := fmt.Sprintf("%s=val_%d", k, rng.IntN(1000))
					env = append(env, entry)
					wantBenign = append(wantBenign, entry)
				}
			}

			got := filterExecEnvironment(env, caseInsensitive, extra...)
			for _, entry := range got {
				key, _, ok := strings.Cut(entry, "=")
				if !ok {
					t.Fatalf("malformed entry leaked: %q", entry)
				}
				if credentialenv.IsSensitive(key) {
					t.Fatalf("sensitive credential leaked: %q", entry)
				}
				lookup := key
				if caseInsensitive {
					lookup = strings.ToUpper(key)
				}
				if _, stripped := extraSet[lookup]; stripped {
					t.Fatalf("extra strip key leaked: %q (caseInsensitive=%v)", entry, caseInsensitive)
				}
			}
			if len(got) != len(wantBenign) {
				t.Fatalf("filtered len = %d, want %d (got=%v want=%v)", len(got), len(wantBenign), got, wantBenign)
			}
			for i := range wantBenign {
				if got[i] != wantBenign[i] {
					t.Fatalf("order/value mismatch at %d: got %q, want %q", i, got[i], wantBenign[i])
				}
			}
		}
	}
}

func TestLimitedOutputBufferProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(33, 44))
	alphabet := "abcXYZ0123 \t\n"

	for range 200 {
		limit := rng.IntN(64) - 4
		buf := NewLimitedOutputBuffer(limit)
		effectiveLimit := max(limit, 0)

		var all strings.Builder
		chunks := rng.IntN(12)
		for range chunks {
			chunkLen := rng.IntN(20)
			var chunk strings.Builder
			for range chunkLen {
				chunk.WriteByte(alphabet[rng.IntN(len(alphabet))])
			}
			p := []byte(chunk.String())
			n, err := buf.Write(p)
			if err != nil || n != len(p) {
				t.Fatalf("Write(%d) = (%d, %v), want (%d, nil)", len(p), n, err, len(p))
			}
			all.Write(p)
		}

		out := buf.String()
		full := all.String()
		capped := full
		if len(capped) > effectiveLimit {
			capped = capped[:effectiveLimit]
		}
		trimmedCapped := strings.TrimSpace(capped)
		want := trimmedCapped
		if len(full) > effectiveLimit && trimmedCapped != "" {
			want += execStderrTruncatedSuffix
		}
		if out != want {
			t.Fatalf("limit=%d full=%q: got %q, want %q", limit, full, out, want)
		}
	}
}

func TestRecentIDSetConcurrencyProperties(t *testing.T) {
	t.Parallel()

	const limit = 16
	const workers = 6
	const opsPerWorker = 200

	var set RecentIDSet
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(seed uint64) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(seed, seed+99))
			for range opsPerWorker {
				id := fmt.Sprintf("evt-%d", rng.IntN(40))
				switch rng.IntN(3) {
				case 0:
					set.Reserve(id, limit, nil)
				case 1:
					reserved, dup := set.Reserve(id, limit, func() bool { return false })
					if reserved {
						t.Errorf("Reserve(%q) returned reserved=true when onAccept returned false", id)
					}
					_ = dup
				case 2:
					set.Forget(id)
				}
			}
		}(uint64(w + 1))
	}
	wg.Wait()

	set.mu.Lock()
	mapLen := len(set.ids)
	listLen := 0
	if set.order != nil {
		listLen = set.order.Len()
	}
	set.mu.Unlock()

	if mapLen != listLen {
		t.Fatalf("internal desync: len(ids)=%d != order.Len()=%d", mapLen, listLen)
	}
	if mapLen > limit {
		t.Fatalf("LRU exceeded limit: len=%d > %d", mapLen, limit)
	}

	probeID := "probe-forget-id"
	set.Forget(probeID)
	if reserved, dup := set.Reserve(probeID, limit, func() bool { return false }); reserved || dup {
		t.Fatalf("rejected Reserve(%q) = (%v, %v), want (false, false)", probeID, reserved, dup)
	}
	if reserved, dup := set.Reserve(probeID, limit, nil); !reserved || dup {
		t.Fatalf("first Reserve(%q) = (%v, %v), want (true, false)", probeID, reserved, dup)
	}
	if reserved, dup := set.Reserve(probeID, limit, nil); reserved || !dup {
		t.Fatalf("duplicate Reserve(%q) = (%v, %v), want (false, true)", probeID, reserved, dup)
	}
	set.Forget(probeID)
	if reserved, dup := set.Reserve(probeID, limit, nil); !reserved || dup {
		t.Fatalf("Reserve(%q) after Forget = (%v, %v), want (true, false)", probeID, reserved, dup)
	}
}
