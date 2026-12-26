package agy

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestUsageDisabledMissingInvalidAndEmptyBuckets(t *testing.T) {
	t.Parallel()

	// Mix of valid, disabled, missing-fraction, amount-only, invalid-fraction, invalid-reset, and nameless buckets.
	got, err := parseUsageOutput([]byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "disabled-5h", "window": "5h", "remaining_fraction": 1, "disabled": true},
							{"id": "missing-frac", "window": "weekly"},
							{"id": "null-frac", "window": "weekly", "remaining_fraction": null},
							{"id": "amount-only-num", "window": "weekly", "remaining_amount": 50},
							{"id": "amount-only-str", "window": "weekly", "remaining_amount": "50"},
							{"id": "neg-frac", "window": "5h", "remaining_fraction": -0.01},
							{"id": "over-frac", "window": "5h", "remaining_fraction": 1.01},
							{"id": "epoch-reset", "window": "5h", "remaining_fraction": 0, "reset_time": "1970-01-01T00:00:00Z"},
							{"id": "bad-reset", "window": "weekly", "remaining_fraction": 0.5, "reset_time": "not-a-timestamp"},
							{"id": "pre-epoch", "window": "weekly", "remaining_fraction": 0.25, "reset_time": "1969-12-31T23:59:59Z"}
						]
					},
					{
						"name": "",
						"buckets": [
							{"remaining_fraction": 0.8}
						]
					}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("parseUsageOutput: %v", err)
	}
	opaqueBucketRe := regexp.MustCompile(`^bucket\.[0-9a-f]{16}$`)
	if len(got) != 3 {
		t.Fatalf("expected 3 valid plans, got %d: %+v", len(got), got)
	}
	seenItems := map[string]bool{}
	for i, p := range got {
		if !opaqueBucketRe.MatchString(p.Item) || seenItems[p.Item] {
			t.Fatalf("bucket[%d] Item = %q, want unique opaque bucket.<16hex>", i, p.Item)
		}
		seenItems[p.Item] = true
	}
	want := []driver.PlanQuota{
		{
			Provider:         "antigravity",
			Item:             got[0].Item,
			Label:            "Gemini Models 5h",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    300,
			RemainingPercent: new(0.0),
			ResetAt:          0,
		},
		{
			Provider:         "antigravity",
			Item:             got[1].Item,
			Label:            "Gemini Models 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(50.0),
			ResetAt:          0,
		},
		{
			Provider:         "antigravity",
			Item:             got[2].Item,
			Label:            "Gemini Models 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(25.0),
			ResetAt:          0,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n%+v\nwant:\n%+v", got, want)
	}

	// Empty groups and all-disabled groups are valid empty snapshots (not errors).
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty_groups", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`},
		{"null_groups", `{"status":"SUCCESS","command":{"name":"usage","data":{}}}`},
		{"all_disabled", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"g","window":"5h","remaining_fraction":1,"disabled":true}]}]}}}`},
		{"only_amount", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"g","window":"5h","remaining_amount":10}]}]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseUsageOutput([]byte(tc.body))
			if err != nil || len(got) != 0 {
				t.Fatalf("got (%+v, %v), want empty nil error", got, err)
			}
		})
	}
}

func TestUsageStableItemsAcrossReorderValueAndResetChanges(t *testing.T) {
	t.Parallel()

	// Includes normal IDs, colliding slug IDs, duplicate cross-group IDs, anonymous buckets,
	// and private/token-like identifiers that must never leak.
	secretToken := "sk-" + strings.Repeat("A", 40)
	oauthToken := "ya29.a0ARrdaM_secret_token_value"

	first, err := parseUsageOutput([]byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9, "reset_time": "2026-12-25T10:00:00Z"},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.8, "reset_time": "2026-12-29T10:00:00Z"},
							{"id": "pool-alpha", "window": "5h", "remaining_fraction": 0.7},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.6},
							{"window": "5h", "remaining_fraction": 0.55},
							{"id": "` + secretToken + `", "window": "weekly", "remaining_fraction": 0.4}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.3},
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.2}
						]
					},
					{
						"name": "alice@example.com",
						"buckets": [
							{"id": "` + oauthToken + `", "window": "5h", "remaining_fraction": 0.1},
							{"window": "weekly", "remaining_fraction": 0.05}
						]
					}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("first parseUsageOutput: %v", err)
	}
	if len(first) != 10 {
		t.Fatalf("expected 10 items, got %d: %+v", len(first), first)
	}

	// Reorder groups and buckets, change remaining_fraction and reset_time.
	second, err := parseUsageOutput([]byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "alice@example.com",
						"buckets": [
							{"window": "weekly", "remaining_fraction": 0.95, "reset_time": "2026-12-30T00:00:00Z"},
							{"id": "` + oauthToken + `", "window": "5h", "remaining_fraction": 0.91}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.88, "reset_time": "2026-12-31T00:00:00Z"},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.77}
						]
					},
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "` + secretToken + `", "window": "weekly", "remaining_fraction": 0.66},
							{"window": "5h", "remaining_fraction": 0.5},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.44},
							{"id": "pool-alpha", "window": "5h", "remaining_fraction": 0.33},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.22, "reset_time": "2027-01-01T00:00:00Z"},
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.0, "reset_time": "2026-12-26T00:00:00Z"}
						]
					}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("second parseUsageOutput: %v", err)
	}

	itemKeyRe := regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	byItem := func(list []driver.PlanQuota) map[string]driver.PlanQuota {
		m := make(map[string]driver.PlanQuota, len(list))
		for _, q := range list {
			if !itemKeyRe.MatchString(q.Item) {
				t.Fatalf("unsafe item key %q", q.Item)
			}
			if _, dup := m[q.Item]; dup {
				t.Fatalf("duplicate item key %q in %+v", q.Item, list)
			}
			for _, secret := range []string{"alice@example.com", "aaaa", "ya29", "arardam", "sk-"} {
				if strings.Contains(strings.ToLower(q.Item), secret) || strings.Contains(strings.ToLower(q.Label), secret) {
					t.Fatalf("private marker %q leaked into %+v", secret, q)
				}
			}
			m[q.Item] = q
		}
		return m
	}

	m1 := byItem(first)
	m2 := byItem(second)
	if len(m1) != len(m2) {
		t.Fatalf("item count changed after reorder: %d vs %d", len(m1), len(m2))
	}
	for item, q1 := range m1 {
		q2, ok := m2[item]
		if !ok {
			t.Fatalf("item %q disappeared after reorder (first=%+v, second=%+v)", item, first, second)
		}
		if q1.Label != q2.Label || q1.WindowMinutes != q2.WindowMinutes || q1.Short != q2.Short {
			t.Fatalf("metadata changed for item %q: %+v vs %+v", item, q1, q2)
		}
	}
	// Verify Gemini 5h updated cleanly to 0% under the same Item key.
	if g := m2["gemini-5h"]; g.RemainingPercent == nil || *g.RemainingPercent != 0 {
		t.Fatalf("gemini-5h after reorder = %+v, want 0%%", g)
	}
}

func TestUsageParseErrorsAndNoLeaks(t *testing.T) {
	t.Parallel()

	secrets := []string{
		"ya29.SECRET-ACCESS-TOKEN-1234567890",
		"1//0gSECRET-REFRESH-TOKEN",
		"alice@example.com",
		"NATIVE_STDOUT_SECRET_PAYLOAD",
	}
	for _, tc := range []struct {
		name   string
		stdout string
	}{
		{"status_error_envelope", `{"status":"ERROR","error":"1//0gSECRET-REFRESH-TOKEN alice@example.com"}`},
		{"malformed_json", `{not-json NATIVE_STDOUT_SECRET_PAYLOAD`},
		{"empty_stdout", "   \n"},
		{"missing_command_data", `{"status":"SUCCESS","response":"unknown command"}`},
		{"wrong_command_name", `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[]}}}`},
		{"trailing_garbage_after_json", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}} NATIVE_STDOUT_SECRET_PAYLOAD`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseUsageOutput([]byte(tc.stdout))
			if got != nil || !errors.Is(err, driver.ErrUnavailable) {
				t.Fatalf("parseUsageOutput(%s) = (%+v, %v), want (nil, ErrUnavailable)", tc.name, got, err)
			}
			msg := err.Error()
			for _, s := range secrets {
				if strings.Contains(msg, s) {
					t.Fatalf("error leaked sensitive text %q: %s", s, msg)
				}
			}
		})
	}
}

func TestUsageSanitizesANSIAndControlLabels(t *testing.T) {
	t.Parallel()

	got, err := parseUsageOutput([]byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "\u001b[31mGemini\nModels\t",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "\u001b[31msecret",
						"buckets": [
							{"id": "fallback-weekly", "window": "weekly", "remaining_fraction": 0.25}
						]
					}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("parseUsageOutput: %v", err)
	}
	if len(got) != 2 || got[0].Label != "Gemini Models 5h" || got[1].Label != "Antigravity 7d" {
		t.Fatalf("sanitized labels = %+v", got)
	}
}

func TestUsageItemStabilityAcrossSiblingChanges(t *testing.T) {
	t.Parallel()

	findByLabel := func(t *testing.T, plans []driver.PlanQuota, label string) driver.PlanQuota {
		t.Helper()
		for _, p := range plans {
			if p.Label == label {
				return p
			}
		}
		t.Fatalf("missing plan with label %q in %+v", label, plans)
		return driver.PlanQuota{}
	}

	const allPresent = `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.8},
							{"id": "pool-alpha", "window": "monthly", "remaining_fraction": 0.7},
							{"id": "shared-id", "window": "daily", "remaining_fraction": 0.6},
							{"window": "quarterly", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "shared-id", "window": "daily", "remaining_fraction": 0.4}
						]
					}
				]
			}
		}
	}`

	initial, err := parseUsageOutput([]byte(allPresent))
	if err != nil {
		t.Fatalf("initial parseUsageOutput: %v", err)
	}
	if len(initial) != 6 {
		t.Fatalf("expected 6 plans, got %d: %+v", len(initial), initial)
	}

	wantGem5h := findByLabel(t, initial, "Gemini Models 5h").Item
	wantPoolAlpha := findByLabel(t, initial, "Gemini Models 7d").Item
	wantPoolDash := findByLabel(t, initial, "Gemini Models monthly").Item
	wantGemShared := findByLabel(t, initial, "Gemini Models daily").Item
	wantAnon := findByLabel(t, initial, "Gemini Models quarterly").Item
	want3pShared := findByLabel(t, initial, "Claude and GPT models daily").Item

	if wantGem5h != "gemini-5h" {
		t.Fatalf("canonical gemini-5h item = %q, want gemini-5h", wantGem5h)
	}
	seen := map[string]bool{}
	for _, it := range []string{wantGem5h, wantPoolAlpha, wantPoolDash, wantGemShared, wantAnon, want3pShared} {
		if seen[it] {
			t.Fatalf("duplicate initial item %q in %+v", it, initial)
		}
		seen[it] = true
	}

	// Sibling disappearance, disabling, and missing fraction must NEVER alter surviving Items.
	mutations := []struct {
		name string
		body string
	}{
		{
			name: "siblings_disappear",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							}
						]
					}
				}
			}`,
		},
		{
			name: "siblings_disabled",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "pool-alpha", "window": "monthly", "remaining_fraction": 0.7, "disabled": true},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							},
							{
								"name": "Claude and GPT models",
								"buckets": [
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.4, "disabled": true}
								]
							}
						]
					}
				}
			}`,
		},
		{
			name: "siblings_lose_fraction",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "pool-alpha", "window": "monthly", "remaining_fraction": null},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							},
							{
								"name": "Claude and GPT models",
								"buckets": [
									{"id": "shared-id", "window": "daily"}
								]
							}
						]
					}
				}
			}`,
		},
	}

	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseUsageOutput([]byte(tc.body))
			if err != nil {
				t.Fatalf("parseUsageOutput: %v", err)
			}
			if len(got) != 4 {
				t.Fatalf("expected 4 surviving plans, got %d: %+v", len(got), got)
			}
			if gotItem := findByLabel(t, got, "Gemini Models 5h").Item; gotItem != wantGem5h {
				t.Errorf("gemini-5h item drifted: got %q want %q", gotItem, wantGem5h)
			}
			if gotItem := findByLabel(t, got, "Gemini Models 7d").Item; gotItem != wantPoolAlpha {
				t.Errorf("pool_alpha item drifted when colliding sibling changed: got %q want %q", gotItem, wantPoolAlpha)
			}
			if gotItem := findByLabel(t, got, "Gemini Models daily").Item; gotItem != wantGemShared {
				t.Errorf("shared-id item drifted when cross-group sibling changed: got %q want %q", gotItem, wantGemShared)
			}
			if gotItem := findByLabel(t, got, "Gemini Models quarterly").Item; gotItem != wantAnon {
				t.Errorf("anonymous item drifted: got %q want %q", gotItem, wantAnon)
			}
		})
	}

	// When siblings reappear, all six Items must match the initial poll exactly.
	reappeared, err := parseUsageOutput([]byte(allPresent))
	if err != nil {
		t.Fatalf("reappeared parseUsageOutput: %v", err)
	}
	if !reflect.DeepEqual(reappeared, initial) {
		t.Fatalf("reappeared plans differed from initial:\ngot:  %+v\nwant: %+v", reappeared, initial)
	}
}

func TestUsageUnknownIdentifierPrivacy(t *testing.T) {
	t.Parallel()

	const (
		uuidID     = "550e8400-e29b-41d4-a716-446655440000"
		compactUID = "550e8400e29b41d4a716446655440000"
		gaiaID     = "104857629384756192834"
		acctID     = "acct_9f8e7d6c5b4a"
		userID     = "user-987654"
		orgID      = "org-acme-42"
		opaqueHex  = "9f8e7d6c5b4a"
		unknownID  = "tenant-internal-pool-weekly"
	)

	got, err := parseUsageOutput([]byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9},
							{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.8},
							{"id": "` + uuidID + `", "window": "5h", "remaining_fraction": 0.7},
							{"id": "` + gaiaID + `", "window": "weekly", "remaining_fraction": 0.6},
							{"id": "` + acctID + `", "window": "` + uuidID + `", "remaining_fraction": 0.5},
							{"id": "` + unknownID + `", "name": "` + opaqueHex + `", "remaining_fraction": 0.4}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-5h", "window": "5h", "remaining_fraction": 0.95},
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.85}
						]
					},
					{
						"name": "Gemini 4 Argon",
						"buckets": [
							{"id": "gemini-argon-wtu-weekly", "window": "weekly", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "` + uuidID + `",
						"buckets": [
							{"id": "` + userID + `", "window": "weekly", "remaining_fraction": 0.3}
						]
					},
					{
						"name": "` + gaiaID + `",
						"buckets": [
							{"window": "5h", "remaining_fraction": 0.2}
						]
					},
					{
						"name": "` + orgID + `",
						"buckets": [
							{"id": "` + compactUID + `", "window": "weekly", "remaining_fraction": 0.1}
						]
					}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("parseUsageOutput: %v", err)
	}
	if len(got) != 12 {
		t.Fatalf("expected 12 plans, got %d: %+v", len(got), got)
	}

	// Canonical public IDs remain readable.
	byItem := map[string]driver.PlanQuota{}
	for _, p := range got {
		byItem[p.Item] = p
	}
	for _, wantCanon := range []string{"gemini-5h", "gemini-weekly", "3p-5h", "3p-weekly"} {
		if _, ok := byItem[wantCanon]; !ok {
			t.Errorf("canonical public item %q missing from %+v", wantCanon, got)
		}
	}

	// Future public model group stays readable in Label while unrecognized ID stays opaque in Item.
	argon := got[8]
	if argon.Label != "Gemini 4 Argon 7d" {
		t.Errorf("future group label = %q, want %q", argon.Label, "Gemini 4 Argon 7d")
	}
	if !strings.HasPrefix(argon.Item, "bucket.") || strings.Contains(argon.Item, "argon") {
		t.Errorf("unrecognized bucket ID leaked into Item: %q", argon.Item)
	}

	// None of the private/UUID/numeric/internal identifiers may appear in ANY Item or Label.
	forbidden := []string{
		"550e8400", "446655440000", "104857629384756192834",
		"acct", "9f8e7d6c", "user-987654", "987654",
		"org-acme", "acme", "tenant-internal",
	}
	itemKeyRe := regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	for _, p := range got {
		if !itemKeyRe.MatchString(p.Item) {
			t.Errorf("invalid item key %q", p.Item)
		}
		lowItem := strings.ToLower(p.Item)
		lowLabel := strings.ToLower(p.Label)
		for _, bad := range forbidden {
			if strings.Contains(lowItem, bad) {
				t.Errorf("private/unknown marker %q leaked into Item %q (plan=%+v)", bad, p.Item, p)
			}
			if strings.Contains(lowLabel, bad) {
				t.Errorf("private/unknown marker %q leaked into Label %q (plan=%+v)", bad, p.Label, p)
			}
		}
	}

	// Groups whose names were UUID/Gaia/org IDs must fall back to readable public labels.
	if got[9].Label != "Antigravity 7d" || got[10].Label != "Antigravity 5h" || got[11].Label != "Antigravity 7d" {
		t.Errorf("private group labels did not fall back safely: %+v", got[9:12])
	}
	// Buckets whose window/name were UUID/hex must drop the private window tag.
	if got[4].Label != "Gemini Models" || got[5].Label != "Gemini Models" {
		t.Errorf("private window/name leaked or distorted label: %+v", got[4:6])
	}
}
