package shared

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
)

func FuzzSanitizePathSegment(f *testing.F) {
	f.Add("com.example.app")
	f.Add("../../etc/passwd")
	f.Add("a\\b\\c")
	f.Add(".. .. ...")
	f.Add("name\x00with\x1fctrl\x7f")
	f.Add(".")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		out := SanitizePathSegment(input)
		if out == "" {
			return
		}
		if out == "." || out == ".." {
			t.Fatalf("SanitizePathSegment(%q) = %q, forbidden dot segment", input, out)
		}
		if strings.ContainsAny(out, "/\\\x00") {
			t.Fatalf("SanitizePathSegment(%q) = %q, contains path separator or NUL", input, out)
		}
		if strings.Contains(out, "..") {
			t.Fatalf("SanitizePathSegment(%q) = %q, contains dotdot", input, out)
		}
		if filepath.Base(out) != out {
			t.Fatalf("SanitizePathSegment(%q) = %q, filepath.Base=%q", input, out, filepath.Base(out))
		}
		for _, r := range out {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("SanitizePathSegment(%q) = %q, contains control rune %U", input, out, r)
			}
		}
	})
}

func TestResolvePriceLadderPointProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(701, 702))
	for iter := range 100 {
		n := 2 + rng.IntN(12)
		priceCents := make([]int64, 0, n)
		seen := map[int64]bool{}
		for len(priceCents) < n {
			c := int64(1 + rng.IntN(50000))
			if seen[c] {
				continue
			}
			seen[c] = true
			priceCents = append(priceCents, c)
		}

		candidates := make([]PriceLadderCandidate, n)
		for i, c := range priceCents {
			candidates[i] = PriceLadderCandidate{
				PricePointID:  fmt.Sprintf("pp-%d", i),
				CustomerPrice: fmt.Sprintf("%d.%02d", c/100, c%100),
			}
		}

		desired := big.NewRat(int64(1+rng.IntN(60000)), 100)
		shuffled := append([]PriceLadderCandidate(nil), candidates...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		for _, mode := range []PriceRounding{PriceRoundingExact, PriceRoundingDown, PriceRoundingUp, PriceRoundingNearest} {
			r1, e1 := ResolvePriceLadderPoint(candidates, desired, mode)
			r2, e2 := ResolvePriceLadderPoint(shuffled, desired, mode)
			if (e1 == nil) != (e2 == nil) {
				t.Fatalf("iter %d mode %s permutation changed error: %v vs %v", iter, mode, e1, e2)
			}
			if e1 == nil && r1.PricePointID != r2.PricePointID {
				t.Fatalf("iter %d mode %s permutation changed choice: %s vs %s", iter, mode, r1.PricePointID, r2.PricePointID)
			}
		}

		downRes, downErr := ResolvePriceLadderPoint(candidates, desired, PriceRoundingDown)
		upRes, upErr := ResolvePriceLadderPoint(candidates, desired, PriceRoundingUp)
		nearRes, nearErr := ResolvePriceLadderPoint(candidates, desired, PriceRoundingNearest)
		if nearErr != nil {
			t.Fatalf("iter %d nearest failed on non-empty ladder: %v", iter, nearErr)
		}
		if downErr == nil {
			if downRes.Price.Cmp(desired) > 0 {
				t.Fatalf("iter %d down %s > desired %s", iter, downRes.Price.RatString(), desired.RatString())
			}
			for _, c := range candidates {
				cp, _ := new(big.Rat).SetString(c.CustomerPrice)
				if cp.Cmp(downRes.Price) > 0 && cp.Cmp(desired) <= 0 {
					t.Fatalf("iter %d down skipped tighter candidate %s between %s and %s", iter, c.CustomerPrice, downRes.CustomerPrice, desired.RatString())
				}
			}
		}
		if upErr == nil {
			if upRes.Price.Cmp(desired) < 0 {
				t.Fatalf("iter %d up %s < desired %s", iter, upRes.Price.RatString(), desired.RatString())
			}
			for _, c := range candidates {
				cp, _ := new(big.Rat).SetString(c.CustomerPrice)
				if cp.Cmp(desired) >= 0 && cp.Cmp(upRes.Price) < 0 {
					t.Fatalf("iter %d up skipped tighter candidate %s between %s and %s", iter, c.CustomerPrice, desired.RatString(), upRes.CustomerPrice)
				}
			}
		}
		if downErr == nil && upErr == nil {
			if downRes.Price.Cmp(upRes.Price) > 0 {
				t.Fatalf("iter %d bracket inverted: down=%s > up=%s", iter, downRes.CustomerPrice, upRes.CustomerPrice)
			}
			if nearRes.Price.Cmp(downRes.Price) != 0 && nearRes.Price.Cmp(upRes.Price) != 0 {
				t.Fatalf("iter %d nearest=%s outside bracket [%s, %s]", iter, nearRes.CustomerPrice, downRes.CustomerPrice, upRes.CustomerPrice)
			}
		}
	}

	dup := []PriceLadderCandidate{
		{PricePointID: "pp-1", CustomerPrice: "9.99"},
		{PricePointID: "pp-2", CustomerPrice: "9.99"},
	}
	if _, err := ResolvePriceLadderPoint(dup, big.NewRat(999, 100), PriceRoundingExact); err == nil {
		t.Fatal("ResolvePriceLadderPoint accepted duplicate distinct IDs at selected price")
	}

	conflict := []PriceLadderCandidate{
		{PricePointID: "pp-1", CustomerPrice: "9.99"},
		{PricePointID: "pp-1", CustomerPrice: "10.99"},
	}
	if _, err := ResolvePriceLadderPoint(conflict, big.NewRat(999, 100), PriceRoundingNearest); err == nil {
		t.Fatal("ResolvePriceLadderPoint accepted conflicting prices for same ID")
	}
}

func FuzzFormatExactPriceDecimal(f *testing.F) {
	f.Add(int64(999), uint8(2), uint8(2))
	f.Add(int64(0), uint8(0), uint8(0))
	f.Add(int64(1), uint8(4), uint8(4))
	f.Add(int64(-1), uint8(1), uint8(3))

	f.Fuzz(func(t *testing.T, num int64, twos, fives uint8) {
		a := int(twos % 6)
		b := int(fives % 6)
		denom := big.NewInt(1)
		for range a {
			denom.Mul(denom, big.NewInt(2))
		}
		for range b {
			denom.Mul(denom, big.NewInt(5))
		}
		r := new(big.Rat).SetFrac(big.NewInt(num), denom)
		formatted := FormatExactPriceDecimal(r)
		if formatted == "-0" {
			t.Fatalf("FormatExactPriceDecimal(%s) emitted -0", r.RatString())
		}
		parsed, ok := new(big.Rat).SetString(formatted)
		if !ok || parsed.Cmp(r) != 0 {
			t.Fatalf("FormatExactPriceDecimal(%s) = %q failed round-trip (parsed=%v ok=%v)", r.RatString(), formatted, parsed, ok)
		}
		if fp := FormatPriceDecimal(r, 6); fp == "-0" {
			t.Fatalf("FormatPriceDecimal(%s, 6) emitted -0", r.RatString())
		}
	})
}

func TestTerritoryCSVNormalizationProperties(t *testing.T) {
	t.Parallel()

	samples := []struct {
		input string
		code  string
	}{
		{"USA", "USA"},
		{"US", "USA"},
		{"United States", "USA"},
		{"Korea, Republic of", "KOR"},
		{"Bolivia, Plurinational State of", "BOL"},
		{"Moldova, Republic of", "MDA"},
		{"Taiwan, Province of China", "TWN"},
		{"JPN", "JPN"},
		{"France", "FRA"},
		{"GBR", "GBR"},
	}

	for _, s := range samples {
		got, err := ascterritory.Normalize(s.input)
		if err != nil || got != s.code {
			t.Fatalf("ascterritory.Normalize(%q) = (%q, %v), want (%q, nil)", s.input, got, err, s.code)
		}
	}

	rng := rand.New(rand.NewPCG(801, 802))
	for iter := range 60 {
		k := 1 + rng.IntN(6)
		var rawNames []string
		var rawPairs []string
		var wantCodes []string
		var wantVals []string
		for j := range k {
			s := samples[rng.IntN(len(samples))]
			val := fmt.Sprintf("pp-%d-%d", iter, j)
			rawNames = append(rawNames, s.input)
			rawPairs = append(rawPairs, s.input+":"+val)
			wantCodes = append(wantCodes, s.code)
			wantVals = append(wantVals, val)
		}

		gotCodes, err := normalizeASCTerritoryCSV(strings.Join(rawNames, ", "))
		if err != nil {
			t.Fatalf("iter %d normalizeASCTerritoryCSV(%v) error: %v", iter, rawNames, err)
		}
		if len(gotCodes) != len(wantCodes) {
			t.Fatalf("iter %d codes len = %d, want %d (%v vs %v)", iter, len(gotCodes), len(wantCodes), gotCodes, wantCodes)
		}
		for i := range wantCodes {
			if gotCodes[i] != wantCodes[i] {
				t.Fatalf("iter %d code[%d] = %q, want %q", iter, i, gotCodes[i], wantCodes[i])
			}
		}

		gotPairs, err := parseASCTerritoryValueCSV(strings.Join(rawPairs, ", "))
		if err != nil {
			t.Fatalf("iter %d parseASCTerritoryValueCSV(%v) error: %v", iter, rawPairs, err)
		}
		if len(gotPairs) != len(wantCodes) {
			t.Fatalf("iter %d pairs len = %d, want %d", iter, len(gotPairs), len(wantCodes))
		}
		for i := range wantCodes {
			if gotPairs[i].TerritoryID != wantCodes[i] || gotPairs[i].Value != wantVals[i] {
				t.Fatalf("iter %d pair[%d] = %+v, want {%s %s}", iter, i, gotPairs[i], wantCodes[i], wantVals[i])
			}
		}
	}
}

func TestMarketingVersionOrderingProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(901, 902))
	genVer := func() []int {
		n := 1 + rng.IntN(3)
		parts := make([]int, n)
		for i := range n {
			parts[i] = rng.IntN(25)
		}
		return parts
	}

	for iter := range 150 {
		a, b, c := genVer(), genVer(), genVer()
		if compareMarketingVersions(a, a) != 0 {
			t.Fatalf("iter %d reflexivity failed for %v", iter, a)
		}
		ab := compareMarketingVersions(a, b)
		ba := compareMarketingVersions(b, a)
		if ab != -ba {
			t.Fatalf("iter %d antisymmetry failed: cmp(%v,%v)=%d cmp(%v,%v)=%d", iter, a, b, ab, b, a, ba)
		}
		bc := compareMarketingVersions(b, c)
		ac := compareMarketingVersions(a, c)
		if ab <= 0 && bc <= 0 && ac > 0 {
			t.Fatalf("iter %d transitivity failed for %v <= %v <= %v", iter, a, b, c)
		}

		padded := append(append([]int(nil), a...), 0, 0)
		if compareMarketingVersions(a, padded) != 0 {
			t.Fatalf("iter %d trailing-zero equivalence failed for %v vs %v", iter, a, padded)
		}

		for _, bump := range []string{VersionBumpMajor, VersionBumpMinor, VersionBumpPatch} {
			bumpedStr, err := bumpMarketingVersion(a, bump)
			if err != nil {
				t.Fatalf("iter %d bumpMarketingVersion(%v, %s) error: %v", iter, a, bump, err)
			}
			bumpedParts, ok := parseMarketingVersion(bumpedStr)
			if !ok {
				t.Fatalf("iter %d bumped version %q failed to parse", iter, bumpedStr)
			}
			if compareMarketingVersions(bumpedParts, a) <= 0 {
				t.Fatalf("iter %d bump(%v, %s)=%q is not strictly greater", iter, a, bump, bumpedStr)
			}
		}
	}
}
