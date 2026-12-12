// Package license checks a Team subscription key with Gumroad's licence API.
//
// The key is checked at most every few days and cached, and a recent good
// check keeps working offline for a grace period, so CI never breaks
// because a network call failed.
package license

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Set at build time with -ldflags.
var (
	ProductID = ""
	VerifyURL = "https://api.gumroad.com/v2/licenses/verify"
)

const (
	recheckAfter = 72 * time.Hour
	graceOffline = 14 * 24 * time.Hour
)

// Status is the result of a licence check.
type Status struct {
	Valid  bool
	Key    string
	Reason string
	// Offline is true when the answer came from the cache.
	Offline bool
}

type cacheFile struct {
	Key       string    `json:"key"`
	ProductID string    `json:"product_id"`
	LastOK    time.Time `json:"last_ok"`
	LastCheck time.Time `json:"last_check"`
	Valid     bool      `json:"valid"`
	Reason    string    `json:"reason,omitempty"`
}

// Path returns where the key and its last check are stored.
func Path() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "modelflip", "license.json")
}

func load() *cacheFile {
	b, err := os.ReadFile(Path())
	if err != nil {
		return &cacheFile{}
	}
	var c cacheFile
	if json.Unmarshal(b, &c) != nil {
		return &cacheFile{}
	}
	return &c
}

func save(c *cacheFile) error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(Path(), b, 0o600)
}

// Key returns the key from MODELFLIP_LICENSE, else the saved one.
func Key() string {
	if k := strings.TrimSpace(os.Getenv("MODELFLIP_LICENSE")); k != "" {
		return k
	}
	return load().Key
}

// Activate checks a key now and saves it if it is valid.
func Activate(ctx context.Context, key string) (Status, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Status{}, errors.New("empty key")
	}
	st, err := verify(ctx, key)
	if err != nil {
		return Status{Key: key}, err
	}
	c := &cacheFile{Key: key, ProductID: ProductID, LastCheck: time.Now().UTC(), Valid: st.Valid, Reason: st.Reason}
	if st.Valid {
		c.LastOK = c.LastCheck
		if err := save(c); err != nil {
			return st, fmt.Errorf("key is valid but could not be saved: %w", err)
		}
	}
	return st, nil
}

// Deactivate removes the saved key.
func Deactivate() error {
	err := os.Remove(Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Check reports whether Team features are unlocked.
func Check(ctx context.Context) Status {
	key := Key()
	if key == "" {
		return Status{Reason: "no Team licence key (set MODELFLIP_LICENSE or run: modelflip license activate KEY)"}
	}
	c := load()
	now := time.Now()
	if c.Key == key && c.ProductID == ProductID && c.Valid && now.Sub(c.LastCheck) < recheckAfter {
		return Status{Valid: true, Key: key, Offline: true}
	}
	st, err := verify(ctx, key)
	if err != nil {
		if c.Key == key && c.ProductID == ProductID && !c.LastOK.IsZero() && now.Sub(c.LastOK) < graceOffline {
			return Status{Valid: true, Key: key, Offline: true, Reason: "licence server unreachable, using last good check"}
		}
		return Status{Key: key, Reason: "could not check the licence: " + err.Error()}
	}
	nc := &cacheFile{Key: key, ProductID: ProductID, LastCheck: now.UTC(), Valid: st.Valid, Reason: st.Reason, LastOK: c.LastOK}
	if c.Key != key {
		nc.LastOK = time.Time{}
	}
	if st.Valid {
		nc.LastOK = now.UTC()
	}
	_ = save(nc)
	return st
}

type gumroadResp struct {
	Success  bool   `json:"success"`
	Message  string `json:"message"`
	Purchase struct {
		Refunded                bool    `json:"refunded"`
		Chargebacked            bool    `json:"chargebacked"`
		SubscriptionEndedAt     *string `json:"subscription_ended_at"`
		SubscriptionCancelledAt *string `json:"subscription_cancelled_at"`
		SubscriptionFailedAt    *string `json:"subscription_failed_at"`
	} `json:"purchase"`
}

var client = &http.Client{Timeout: 15 * time.Second}

func verify(ctx context.Context, key string) (Status, error) {
	if ProductID == "" {
		return Status{Key: key, Reason: "this build has no licence product configured"}, nil
	}
	form := url.Values{"product_id": {ProductID}, "license_key": {key}, "increment_uses_count": {"false"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Status{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return Status{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// Gumroad answers 404 with success=false for an unknown key.
	if resp.StatusCode >= 500 {
		return Status{}, fmt.Errorf("licence server: HTTP %d", resp.StatusCode)
	}
	var g gumroadResp
	if err := json.Unmarshal(body, &g); err != nil {
		return Status{}, fmt.Errorf("licence server: unexpected answer (HTTP %d)", resp.StatusCode)
	}
	st := Status{Key: key}
	p := g.Purchase
	switch {
	case !g.Success:
		st.Reason = "key not recognised"
	case p.Refunded:
		st.Reason = "purchase was refunded"
	case p.Chargebacked:
		st.Reason = "purchase was charged back"
	case p.SubscriptionEndedAt != nil && *p.SubscriptionEndedAt != "":
		st.Reason = "subscription has ended"
	case p.SubscriptionFailedAt != nil && *p.SubscriptionFailedAt != "":
		st.Reason = "the last subscription payment failed"
	default:
		st.Valid = true
	}
	return st, nil
}
