package license

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func fakeGumroad(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		f, _ := url.ParseQuery(string(body))
		if f.Get("product_id") != "prod1" || f.Get("increment_uses_count") != "false" {
			t.Errorf("form %v", f)
		}
		switch f.Get("license_key") {
		case "GOOD":
			io.WriteString(w, `{"success":true,"purchase":{"refunded":false,"chargebacked":false,"subscription_ended_at":null,"subscription_cancelled_at":"2026-12-01","subscription_failed_at":null}}`)
		case "REFUNDED":
			io.WriteString(w, `{"success":true,"purchase":{"refunded":true}}`)
		case "ENDED":
			io.WriteString(w, `{"success":true,"purchase":{"subscription_ended_at":"2026-11-01T00:00:00Z"}}`)
		case "FAILED":
			io.WriteString(w, `{"success":true,"purchase":{"subscription_failed_at":"2026-11-01T00:00:00Z"}}`)
		case "DOWN":
			w.WriteHeader(502)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"success":false,"message":"That license does not exist for the provided product."}`)
		}
	}))
	return srv, &calls
}

func setup(t *testing.T) (*httptest.Server, *atomic.Int32) {
	srv, calls := fakeGumroad(t)
	t.Cleanup(srv.Close)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MODELFLIP_LICENSE", "")
	oldP, oldU := ProductID, VerifyURL
	ProductID, VerifyURL = "prod1", srv.URL
	t.Cleanup(func() { ProductID, VerifyURL = oldP, oldU })
	return srv, calls
}

func TestKeyStates(t *testing.T) {
	setup(t)
	ctx := context.Background()
	for key, valid := range map[string]bool{"GOOD": true, "REFUNDED": false, "ENDED": false, "FAILED": false, "NOPE": false} {
		st, err := verify(ctx, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if st.Valid != valid {
			t.Errorf("%s: valid=%v reason=%q", key, st.Valid, st.Reason)
		}
	}
	if _, err := verify(ctx, "DOWN"); err == nil {
		t.Error("5xx must be an error, not an invalid key")
	}
}

func TestActivateCacheAndGrace(t *testing.T) {
	srv, calls := setup(t)
	ctx := context.Background()
	if st := Check(ctx); st.Valid {
		t.Fatal("no key must be free edition")
	}
	if _, err := Activate(ctx, "NOPE"); err != nil {
		t.Fatal(err)
	}
	if Key() != "" {
		t.Fatal("an invalid key must not be saved")
	}
	st, err := Activate(ctx, " GOOD ")
	if err != nil || !st.Valid || Key() != "GOOD" {
		t.Fatalf("activate: %+v %v", st, err)
	}
	n := calls.Load()
	if st := Check(ctx); !st.Valid || !st.Offline || calls.Load() != n {
		t.Fatal("a fresh check must come from the cache without a network call")
	}
	// Server down and cache stale: the grace period keeps CI working.
	c := load()
	c.LastCheck = c.LastCheck.AddDate(0, 0, -5)
	save(c)
	srv.Close()
	if st := Check(ctx); !st.Valid || !st.Offline {
		t.Fatalf("grace: %+v", st)
	}
	// Past the grace period it stops.
	c = load()
	c.LastOK = c.LastOK.AddDate(0, 0, -30)
	c.LastCheck = c.LastOK
	save(c)
	if st := Check(ctx); st.Valid {
		t.Fatal("grace must end")
	}
	if err := Deactivate(); err != nil || Key() != "" {
		t.Fatal("deactivate")
	}
}

func TestEnvKeyWins(t *testing.T) {
	setup(t)
	t.Setenv("MODELFLIP_LICENSE", "GOOD")
	if st := Check(context.Background()); !st.Valid {
		t.Fatalf("%+v", st)
	}
}

func TestNoProductConfigured(t *testing.T) {
	setup(t)
	ProductID = ""
	st, err := verify(context.Background(), "GOOD")
	if err != nil || st.Valid {
		t.Fatal("a build without a product id must not unlock anything")
	}
}
