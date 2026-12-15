package components

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"go.qbee.io/client"
	"go.qbee.io/connect/internal/apierror"
	"go.qbee.io/connect/internal/model"
)

type loginDelegate interface {
	GetWindow() fyne.Window
	GetClient() *client.Client
	DisplayError(string, string)
	GetContext() context.Context
	FetchUser(ctx context.Context, cli *client.Client) (*model.User, error)
	SetUser(user *model.User)
	RefreshUI()
	PersistLoginConfig() error
}

var minPollInterval = time.Second

var errDeviceCodeExpired = errors.New("device code has expired")

type pollSession struct {
	ld         loginDelegate
	deviceAuth *client.OAuth2DeviceAuthorizationResponse
	interval   time.Duration
	dialog     dialog.Dialog
	onLoggedIn func()

	ctx    context.Context
	cancel context.CancelFunc

	// mu ensures a poll result that arrives after the dialog is closed is discarded.
	mu sync.Mutex

	// done is closed when the poll goroutine returns.
	done chan struct{}
}

// NewLoginDialog starts the OAuth2 device authorization flow and shows the login dialog with the
// verification link and user code
func NewLoginDialog(ld loginDelegate) {
	newLoginDialog(ld, "", nil)
}

// NewAccountLoginDialog is NewLoginDialog with a hint to pick accountName in the browser.
func NewAccountLoginDialog(ld loginDelegate, accountName string, onLoggedIn func()) {
	newLoginDialog(ld, accountName, onLoggedIn)
}

func newLoginDialog(ld loginDelegate, accountName string, onLoggedIn func()) *pollSession {
	deviceAuth, err := ld.GetClient().OAuth2DeviceAuthorizationRequest(ld.GetContext())
	if err != nil {
		ld.DisplayError("Authentication Error", fmt.Sprintf("failed to initiate device authorization: %s", apierror.Message(err)))
		return nil
	}

	parsedURL, err := url.Parse(deviceAuth.VerificationURI)
	if err != nil {
		ld.DisplayError("Authentication Error", fmt.Sprintf("failed to initiate device authorization: %v", err))
		return nil
	}

	authLink := widget.NewHyperlink(deviceAuth.VerificationURI, parsedURL)
	codeLabel := widget.NewLabel(fmt.Sprintf("User Code: %s", deviceAuth.UserCode))
	loaderLabel := widget.NewLabel("Waiting for authentication")

	content := container.NewVBox(widget.NewLabel("Click the link to log in:"))
	if accountName != "" {
		hint := widget.NewLabel(fmt.Sprintf(
			"The sign-in uses the account that is active in your browser. Switch to %s there before you approve.",
			accountName))
		hint.Wrapping = fyne.TextWrapWord
		content.Add(hint)
	}
	content.Add(authLink)
	content.Add(codeLabel)
	content.Add(loaderLabel)

	ctx, cancel := context.WithCancel(ld.GetContext())
	s := &pollSession{
		ld:         ld,
		deviceAuth: deviceAuth,
		interval:   max(time.Duration(deviceAuth.Interval)*time.Second, minPollInterval),
		dialog:     dialog.NewCustom("Authentication Required", "Close", content, ld.GetWindow()),
		onLoggedIn: onLoggedIn,
		ctx:        ctx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}

	s.dialog.SetOnClosed(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancel()
	})
	s.dialog.Resize(fyne.NewSize(500, 400))
	s.dialog.Show()

	go animateLoader(ctx, loaderLabel)
	go func() {
		defer close(s.done)
		s.poll()
	}()
	return s
}

func animateLoader(ctx context.Context, label *widget.Label) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for iter := 1; ; iter++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		text := fmt.Sprintf("Waiting for authentication%s", strings.Repeat(".", iter%4))
		fyne.Do(func() { label.SetText(text) })
	}
}

func (s *pollSession) accept(apply func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	apply()
	return true
}

func (s *pollSession) poll() {
	expiresAt := time.Now().Add(time.Duration(s.deviceAuth.ExpiresIn) * time.Second)
	timer := time.NewTimer(s.interval)
	defer timer.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}

		if !time.Now().Before(expiresAt) {
			s.fail(errDeviceCodeExpired)
			return
		}

		tokenResponse, err := s.ld.GetClient().OAuth2GetTokenForDeviceCode(s.ctx, s.deviceAuth.DeviceCode)
		if errors.Is(err, client.ErrOAuth2AuthorizationPending) {
			timer.Reset(s.interval)
			continue
		}
		if err != nil {
			s.fail(err)
			return
		}
		s.complete(tokenResponse)
		return
	}
}

func (s *pollSession) fail(err error) {
	var msg string
	switch {
	case errors.Is(err, client.ErrOAuth2BadVerificationCode):
		msg = "invalid verification code provided"
	case errors.Is(err, client.ErrOAuth2AuthorizationDeclined):
		msg = "authorization was declined by the user"
	case errors.Is(err, client.ErrOAuth2ExpiredToken), errors.Is(err, errDeviceCodeExpired):
		msg = errDeviceCodeExpired.Error()
	default:
		msg = apierror.Message(err)
	}

	if !s.accept(func() {}) {
		return
	}
	s.finish(func() { s.ld.DisplayError("Authentication Error", msg) })
}

func (s *pollSession) complete(tokenResponse *client.OAuth2TokenResponse) {
	cli := s.ld.GetClient()
	// Without a refresh token: the client library saves refreshed tokens to disk by itself.
	candidate := client.New().
		WithBaseURL(cli.GetBaseURL()).
		WithHTTPClient(cli.GetHTTPClient()).
		WithAuthToken(tokenResponse.AccessToken)

	user, err := s.ld.FetchUser(s.ctx, candidate)
	if err != nil {
		if !s.accept(func() {}) {
			return
		}
		s.finish(func() {
			s.ld.DisplayError("Authentication Error", fmt.Sprintf("failed to load user data after authentication: %s", apierror.Message(err)))
		})
		return
	}

	var persistErr error
	if !s.accept(func() {
		cli.WithAuthToken(tokenResponse.AccessToken)
		// The user response can set a newer refresh token.
		cli.SetRefreshToken(cmp.Or(candidate.GetRefreshToken(), tokenResponse.RefreshToken))
		s.ld.SetUser(user)
		persistErr = s.ld.PersistLoginConfig()
	}) {
		return
	}

	s.finish(func() {
		if persistErr != nil {
			s.ld.DisplayError("Authentication Error", fmt.Sprintf("failed to save login configuration: %v", persistErr))
		}
		if s.onLoggedIn != nil {
			s.onLoggedIn()
		}
	})
}

func (s *pollSession) finish(report func()) {
	fyne.Do(func() {
		s.dialog.Hide()
		s.ld.RefreshUI()
		report()
	})
}
