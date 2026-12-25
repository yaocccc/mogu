package agy

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/backend/brand"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	usageWaitDelay     = time.Second
	maxUsageOutputSize = 1 << 20 // 1 MiB
	maxUsageBuckets    = 64
	maxUsageLabelBytes = 96
	maxResetAtMilli    = 1<<53 - 1
)

var (
	// Canonical public bucket identifiers from `agy usage --json`.
	// All unrecognized IDs use a stable opaque digest instead of exposing
	// arbitrary native identifiers directly.
	canonicalUsageBucketIDs = map[string]bool{
		"gemini-5h":     true,
		"gemini-weekly": true,
		"3p-5h":         true,
		"3p-weekly":     true,
	}

	usageLabelSafe = regexp.MustCompile(`^[\p{L}\p{N} .,()+-]+$`)
	usageUUID      = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	usageLongNum   = regexp.MustCompile(`\d{6,}`)
	usagePrivate   = regexp.MustCompile(`(?i)\b(password|passwd|passphrase|credential|secret|authorization|bearer|token|oauth|cookie|account|acct|user|uid|org|tenant|customer|project|sk|ya29)\b`)
)

type usageEnvelope struct {
	Status  string `json:"status"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []usageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type usageGroup struct {
	Name    string        `json:"name"`
	Buckets []usageBucket `json:"buckets"`
}

type usageBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

// UsageProviders lists the single provider UsageFor accepts; it performs no IO.
func (d *Driver) UsageProviders() []string { return []string{providerName} }

// UsageFor queries Antigravity CLI plan quotas via `agy usage --json`.
// Because `agy usage` lacks --gemini-dir/--app-data-dir, resolves credentials
// through shared host storage, and returns no account identity, custom roots
// fail closed instead of querying the daemon's default account.
func (d *Driver) UsageFor(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
	if provider != providerName {
		return nil, driver.ErrUnknownUsageProvider
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := d.verifyUsageScope(); err != nil {
		return nil, err
	}
	raw, err := d.runUsageCommand(ctx)
	if err != nil {
		return nil, err
	}
	return parseUsageOutput(raw)
}

func (d *Driver) verifyUsageScope() error {
	if err := d.store.Scope().Verify(); err != nil {
		return fmt.Errorf("%w: %w", driver.ErrUnavailable, err)
	}
	defRoot, err := store.DefaultRoot()
	if err != nil {
		return fmt.Errorf("%w: %w", driver.ErrUnavailable, err)
	}
	defReal, err := fsutil.ResolveTrustedPath(defRoot, true)
	if err != nil {
		return fmt.Errorf("%w: %w", driver.ErrUnavailable, store.ErrOwnership)
	}
	if d.store.Scope().Root() != defReal {
		return fmt.Errorf("%w: agy usage is unavailable for custom storage roots", driver.ErrUnavailable)
	}
	return nil
}

func (d *Driver) usageEnv() []string {
	return setEnvVar(d.commandEnv(), "AGY_CLI_DISABLE_AUTO_UPDATE", "true")
}

func (d *Driver) runUsageCommand(ctx context.Context) ([]byte, error) {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	cmd := exec.CommandContext(runCtx, d.bin, "usage", "--json")
	if err := procutil.SetGroupCancel(cmd, usageWaitDelay); err != nil {
		return nil, fmt.Errorf("%w: agy usage process group unavailable", driver.ErrUnavailable)
	}
	cmd.Env = d.usageEnv()
	stdout := &limitedBuffer{max: maxUsageOutputSize, onOverflow: cancelRun}
	cmd.Stdout = stdout
	// Leave Stdin and Stderr nil so os/exec connects them directly to os.DevNull.
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%w: agy usage output too large", driver.ErrUnavailable)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: agy usage failed", driver.ErrUnavailable)
	}
	return stdout.buf.Bytes(), nil
}

func parseUsageOutput(stdout []byte) ([]driver.PlanQuota, error) {
	var env usageEnvelope
	if err := json.Unmarshal(stdout, &env); err != nil {
		return nil, fmt.Errorf("%w: invalid agy usage output", driver.ErrUnavailable)
	}
	if !strings.EqualFold(strings.TrimSpace(env.Status), "SUCCESS") {
		return nil, fmt.Errorf("%w: agy usage failed", driver.ErrUnavailable)
	}
	if env.Command == nil || env.Command.Data == nil || !strings.EqualFold(strings.TrimSpace(env.Command.Name), "usage") {
		return nil, fmt.Errorf("%w: invalid agy usage output", driver.ErrUnavailable)
	}

	var out []driver.PlanQuota
	seenItem := map[string]bool{}
	for _, g := range env.Command.Data.Groups {
		groupRaw := strings.TrimSpace(g.Name)
		groupLabel := safeUsageLabel(groupRaw, 64)
		for _, b := range g.Buckets {
			if b.Disabled {
				continue
			}
			// Preserve genuine zero and never interpret missing percentages as zero.
			// Unknown fields such as remaining_amount are ignored rather than mapped to credits.
			if b.RemainingFraction == nil {
				continue
			}
			frac := *b.RemainingFraction
			if math.IsNaN(frac) || math.IsInf(frac, 0) || frac < 0 || frac > 1 {
				continue
			}
			item, ok := usageBucketItem(groupRaw, b)
			if !ok || seenItem[item] {
				continue
			}
			seenItem[item] = true

			remaining := frac * 100
			if remaining == 0 {
				remaining = 0
			}
			winRaw := strings.TrimSpace(b.Window)
			windowMins, windowTag := parseUsageWindow(winRaw, b.Name, groupLabel)
			ident := usageBucketIdentity(groupLabel, b)
			out = append(out, driver.PlanQuota{
				Provider:         providerName,
				Item:             item,
				Label:            buildUsageLabel(groupLabel, windowTag),
				Short:            ident.Short,
				Logo:             ident.Logo,
				WindowMinutes:    windowMins,
				RemainingPercent: &remaining,
				ResetAt:          parseUsageResetTime(b.ResetTime),
			})
			if len(out) >= maxUsageBuckets {
				return out, nil
			}
		}
	}
	return out, nil
}

// usageBucketItem derives a stable, unique, privacy-safe public Item purely
// from this bucket's own fields, independent of sibling presence, ordering,
// values, or reset times. Only canonical well-known public bucket IDs appear
// verbatim; unrecognized IDs and anonymous buckets use stable group-scoped
// opaque digests so private IDs never leak and colliding/duplicate IDs never drift.
func usageBucketItem(groupRaw string, b usageBucket) (string, bool) {
	idRaw := strings.TrimSpace(b.ID)
	if idRaw != "" {
		if canonicalUsageBucketIDs[idRaw] {
			return idRaw, true
		}
		return "bucket." + usageDigest("id\x00"+groupRaw+"\x00"+idRaw), true
	}
	winLower := strings.ToLower(strings.TrimSpace(b.Window))
	nameRaw := strings.TrimSpace(b.Name)
	if groupRaw == "" && winLower == "" && nameRaw == "" {
		return "", false
	}
	return "anon." + usageDigest("anon\x00"+groupRaw+"\x00"+winLower+"\x00"+nameRaw), true
}

func usageDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func usageBucketIdentity(groupLabel string, b usageBucket) driver.Identity {
	idLower := strings.ToLower(strings.TrimSpace(b.ID))
	switch {
	case idLower == "3p-5h" || idLower == "3p-weekly" || strings.HasPrefix(idLower, "3p-"):
		return brand.Antigravity
	case idLower == "gemini-5h" || idLower == "gemini-weekly" || strings.HasPrefix(idLower, "gemini-"):
		return brand.Gemini
	}
	if groupLabel != "" {
		hasGemini := false
		for _, tok := range strings.FieldsFunc(strings.ToLower(groupLabel), func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
		}) {
			switch tok {
			case "claude", "gpt", "openai", "anthropic", "3p":
				return brand.Antigravity
			case "gemini":
				hasGemini = true
			}
		}
		if hasGemini {
			return brand.Gemini
		}
	}
	return brand.Antigravity
}

func parseUsageWindow(winRaw, bucketName, groupLabel string) (windowMins int64, windowTag string) {
	switch strings.ToLower(winRaw) {
	case "5h":
		return 300, "5h"
	case "weekly":
		return 10080, "7d"
	}
	if tag := safeUsageLabel(winRaw, 24); tag != "" {
		return 0, tag
	}
	if winRaw == "" {
		if tag := safeUsageLabel(bucketName, 24); tag != "" && !strings.EqualFold(tag, groupLabel) {
			return 0, tag
		}
	}
	return 0, ""
}

func buildUsageLabel(groupLabel, windowTag string) string {
	base := cmp.Or(groupLabel, "Antigravity")
	if windowTag == "" {
		return base
	}
	label := base + " " + windowTag
	if len(label) <= maxUsageLabelBytes {
		return label
	}
	return "Antigravity " + windowTag
}

func safeUsageLabel(raw string, maxBytes int) string {
	if strings.ContainsAny(raw, "@/\\:=_") {
		return ""
	}
	cleaned := store.Sanitize(raw, maxBytes*2)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" || len(cleaned) > maxBytes {
		return ""
	}
	if !usageLabelSafe.MatchString(cleaned) || usageUUID.MatchString(cleaned) ||
		usageLongNum.MatchString(cleaned) || usagePrivate.MatchString(cleaned) ||
		hasOpaqueToken(cleaned) {
		return ""
	}
	return cleaned
}

// hasOpaqueToken reports whether s contains a machine-generated alphanumeric
// token (such as a hex ID, compact UUID, or API key) rather than a human label.
func hasOpaqueToken(s string) bool {
	run, letters, digits := 0, 0, 0
	opaque := func() bool {
		return run >= 24 || (run >= 8 && letters > 0 && digits > 0)
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			run++
			letters++
		case c >= '0' && c <= '9':
			run++
			digits++
		default:
			if opaque() {
				return true
			}
			run, letters, digits = 0, 0, 0
		}
	}
	return opaque()
}

func parseUsageResetTime(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0
	}
	ms := ts.UnixMilli()
	if ms <= 0 || ms > maxResetAtMilli {
		return 0
	}
	return ms
}
