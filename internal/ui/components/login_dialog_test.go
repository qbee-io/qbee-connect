package components

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"go.qbee.io/connect/internal/testutil"
)

func fastPolling(t *testing.T) {
	t.Helper()
	prev := minPollInterval
	minPollInterval = time.Millisecond
	t.Cleanup(func() { minPollInterval = prev })
}

const deviceCodeResponse = `{"device_code":"dc","user_code":"ABCD","verification_uri":"https://example.com/device","expires_in":60,"interval":0}`

func loginServer(t *testing.T, d *fakeDelegate, token http.HandlerFunc) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/devicecode", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(deviceCodeResponse))
	})
	mux.HandleFunc("POST /oauth2/token", token)
	d.withServer(t, mux.ServeHTTP)
}

func respond(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func tokenAfterPending(pending int32) http.HandlerFunc {
	var calls atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= pending {
			respond(w, http.StatusBadRequest, `{"error":"authorization_pending"}`)
			return
		}
		respond(w, http.StatusOK, `{"access_token":"new-token","refresh_token":"new-refresh"}`)
	}
}

func (f *fakeDelegate) calls() (loggedIn, persisted int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loggedInCalls, f.persistedCalls
}

func waitForRefresh(t *testing.T, d *fakeDelegate) {
	t.Helper()
	eventually(t, func() bool { n, _ := d.refreshes(); return n > 0 }, "UI refreshed")
}

func overlayCount(d *fakeDelegate) int {
	return len(d.win.Canvas().Overlays().List())
}

func TestNewLoginDialog_DeviceAuthorizationFails(t *testing.T) {
	d := newFakeDelegate(t)
	d.withServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"unavailable"}`))
	})

	NewLoginDialog(d)

	if errs := d.errorTitles(); len(errs) != 1 || errs[0] != "Authentication Error" {
		t.Fatalf("errors = %v, want one Authentication Error", errs)
	}
	if overlays := d.win.Canvas().Overlays().List(); len(overlays) != 0 {
		t.Fatalf("no dialog should be shown on failure, got %d overlays", len(overlays))
	}
}

func TestNewLoginDialog_InvalidVerificationURI(t *testing.T) {
	d := newFakeDelegate(t)
	d.withServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device_code":"dc","user_code":"ABCD","verification_uri":"://bad uri","expires_in":60,"interval":1}`))
	})

	NewLoginDialog(d)

	if errs := d.errorTitles(); len(errs) != 1 || errs[0] != "Authentication Error" {
		t.Fatalf("errors = %v, want one Authentication Error", errs)
	}
	if overlays := d.win.Canvas().Overlays().List(); len(overlays) != 0 {
		t.Fatalf("no dialog should be shown on failure, got %d overlays", len(overlays))
	}
}

func TestNewLoginDialog_Success(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	loginServer(t, d, tokenAfterPending(2))

	NewLoginDialog(d)
	waitForRefresh(t, d)

	if loggedIn, persisted := d.calls(); loggedIn != 1 || persisted != 1 {
		t.Errorf("SetLoggedIn calls = %d, PersistLoginConfig calls = %d, want 1 and 1", loggedIn, persisted)
	}
	if d.cli.GetAuthToken() != "new-token" || d.cli.GetRefreshToken() != "new-refresh" {
		t.Errorf("tokens = %q, %q", d.cli.GetAuthToken(), d.cli.GetRefreshToken())
	}
	if errs := d.errorTitles(); len(errs) != 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
	if n := overlayCount(d); n != 0 {
		t.Errorf("dialog should be closed, got %d overlays", n)
	}
}

func TestNewAccountLoginDialog_ShowsHintAndCallsBack(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	release := make(chan struct{})
	token := tokenAfterPending(0)
	loginServer(t, d, func(w http.ResponseWriter, r *http.Request) {
		<-release
		token(w, r)
	})

	var called atomic.Bool
	NewAccountLoginDialog(d, "Beta", func() {
		if n, _ := d.refreshes(); n != 1 {
			t.Errorf("UI should be refreshed before the callback, refreshes = %d", n)
		}
		called.Store(true)
	})

	top := d.win.Canvas().Overlays().Top()
	if _, ok := testutil.Find(top, func(l *widget.Label) bool {
		return strings.Contains(l.Text, "Switch to Beta there before you approve")
	}); !ok {
		t.Error("expected the hint naming the account")
	}
	close(release)

	eventually(t, called.Load, "callback called")
	if n := overlayCount(d); n != 0 {
		t.Errorf("dialog should be closed, got %d overlays", n)
	}
}

func TestNewLoginDialog_NoHintWithoutAccount(t *testing.T) {
	d := newFakeDelegate(t)
	d.withServer(t, func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"device_code":"dc","user_code":"ABCD","verification_uri":"https://example.com/device","expires_in":600,"interval":60}`)
	})

	NewLoginDialog(d)
	top := d.win.Canvas().Overlays().Top()
	if _, ok := testutil.Find(top, func(l *widget.Label) bool { return strings.Contains(l.Text, "browser") }); ok {
		t.Error("the plain login dialog should not show the account hint")
	}
	closeDialog(t, d)
}

func closeDialog(t *testing.T, d *fakeDelegate) {
	t.Helper()
	btn, ok := testutil.Find(d.win.Canvas().Overlays().Top(), func(b *widget.Button) bool { return b.Text == "Close" })
	if !ok {
		t.Fatal("Close button not found")
	}
	test.Tap(btn)
}

func TestNewLoginDialog_Failures(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantMsg string
	}{
		{"declined", http.StatusBadRequest, `{"error":"authorization_declined"}`, "authorization was declined by the user"},
		{"bad code", http.StatusBadRequest, `{"error":"bad_verification_code"}`, "invalid verification code provided"},
		{"expired", http.StatusBadRequest, `{"error":"expired_token"}`, "device code has expired"},
		{"refused, nested", http.StatusForbidden, `{"error":{"code":403,"message":"second factor required"}}`, "second factor required"},
		{"refused, flat", http.StatusForbidden, `{"code":403,"message":"account disabled"}`, "account disabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fastPolling(t)
			d := newFakeDelegate(t)
			loginServer(t, d, func(w http.ResponseWriter, _ *http.Request) { respond(w, tt.status, tt.body) })
			d.cli.WithAuthToken("old-token")

			var called atomic.Bool
			NewAccountLoginDialog(d, "Beta", func() { called.Store(true) })
			waitForRefresh(t, d)

			if msgs := d.errorMessages(); len(msgs) != 1 || msgs[0] != tt.wantMsg {
				t.Errorf("messages = %q, want %q", msgs, tt.wantMsg)
			}
			if loggedIn, _ := d.calls(); loggedIn != 0 {
				t.Errorf("SetLoggedIn must not be called, got %d calls", loggedIn)
			}
			if d.cli.GetAuthToken() != "old-token" {
				t.Errorf("auth token = %q, want the old one", d.cli.GetAuthToken())
			}
			if called.Load() {
				t.Error("the success callback must not run")
			}
			if n := overlayCount(d); n != 0 {
				t.Errorf("dialog should be closed, got %d overlays", n)
			}
		})
	}
}

func TestNewLoginDialog_CodeExpiresWhileWaiting(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	var tokenRequests atomic.Int32
	d.withServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			tokenRequests.Add(1)
		}
		respond(w, http.StatusOK, `{"device_code":"dc","user_code":"ABCD","verification_uri":"https://example.com/device","expires_in":0,"interval":0}`)
	})

	NewLoginDialog(d)
	waitForRefresh(t, d)

	if msgs := d.errorMessages(); len(msgs) != 1 || msgs[0] != "device code has expired" {
		t.Errorf("messages = %q", msgs)
	}
	if n := tokenRequests.Load(); n != 0 {
		t.Errorf("no token request expected after expiry, got %d", n)
	}
	if n := overlayCount(d); n != 0 {
		t.Errorf("dialog should be closed, got %d overlays", n)
	}
}

func TestNewLoginDialog_CloseDiscardsPendingResult(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	requested := make(chan struct{}, 1)
	release := make(chan struct{})
	token := tokenAfterPending(0)
	loginServer(t, d, func(w http.ResponseWriter, r *http.Request) {
		select {
		case requested <- struct{}{}:
		default:
		}
		<-release
		token(w, r)
	})
	t.Cleanup(func() { close(release) })
	d.cli.WithAuthToken("old-token")

	NewLoginDialog(d)
	<-requested
	closeDialog(t, d)

	// Give the poll goroutine time to act on a result it must discard.
	time.Sleep(100 * time.Millisecond)

	if d.cli.GetAuthToken() != "old-token" {
		t.Errorf("auth token = %q, want the old one", d.cli.GetAuthToken())
	}
	if loggedIn, persisted := d.calls(); loggedIn != 0 || persisted != 0 {
		t.Errorf("SetLoggedIn calls = %d, PersistLoginConfig calls = %d, want none", loggedIn, persisted)
	}
	if n, _ := d.refreshes(); n != 0 {
		t.Errorf("refreshes = %d, want 0", n)
	}
	if errs := d.errorTitles(); len(errs) != 0 {
		t.Errorf("no error should be shown, got %v", errs)
	}
}

func TestPollSession_AcceptAfterClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &pollSession{ctx: ctx, cancel: cancel}

	if !s.accept(func() {}) {
		t.Fatal("accept should run while the dialog is open")
	}
	cancel()
	ran := false
	if s.accept(func() { ran = true }) || ran {
		t.Fatal("accept must not run after the dialog was closed")
	}
}

func TestNewLoginDialog_UserLoadFailsRestoresTokens(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	loginServer(t, d, tokenAfterPending(0))
	d.cli.WithAuthToken("old-token")
	d.cli.SetRefreshToken("old-refresh")
	d.loggedInErr = errors.New("user unavailable")

	var called atomic.Bool
	NewAccountLoginDialog(d, "Beta", func() { called.Store(true) })
	waitForRefresh(t, d)

	if d.cli.GetAuthToken() != "old-token" || d.cli.GetRefreshToken() != "old-refresh" {
		t.Errorf("tokens = %q, %q, want the previous ones", d.cli.GetAuthToken(), d.cli.GetRefreshToken())
	}
	if msgs := d.errorMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "user unavailable") {
		t.Errorf("messages = %q", msgs)
	}
	if _, persisted := d.calls(); persisted != 0 {
		t.Error("login config must not be written when the user cannot be loaded")
	}
	if called.Load() {
		t.Error("the success callback must not run")
	}
	if n := overlayCount(d); n != 0 {
		t.Errorf("dialog should be closed, got %d overlays", n)
	}
}

func TestNewLoginDialog_PersistFailsKeepsSession(t *testing.T) {
	fastPolling(t)
	d := newFakeDelegate(t)
	loginServer(t, d, tokenAfterPending(0))
	d.persistErr = errors.New("disk full")

	NewLoginDialog(d)
	waitForRefresh(t, d)

	if d.cli.GetAuthToken() != "new-token" {
		t.Errorf("auth token = %q, want the new one", d.cli.GetAuthToken())
	}
	if msgs := d.errorMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "disk full") {
		t.Errorf("messages = %q", msgs)
	}
	if n := overlayCount(d); n != 0 {
		t.Errorf("dialog should be closed, got %d overlays", n)
	}
}
