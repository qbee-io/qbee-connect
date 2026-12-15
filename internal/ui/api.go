package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"go.qbee.io/client"
	"go.qbee.io/connect/internal/apierror"
	"go.qbee.io/connect/internal/model"
)

const tagsListPath = "/api/v2/tagslist"

// GetGroups fetches all groups from the backend
func (app *App) GetGroups() *client.GroupTree {
	var allGroups *client.GroupTree
	var err error
	app.AuthenticatedRequest(func() error {
		allGroups, err = app.cli.GroupTreeGet(app.ctx, false)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return &client.GroupTree{}
	}
	return allGroups
}

// GetTags fetches all tags from the backend
func (app *App) GetTags() []string {
	var allTags []string
	var err error
	app.AuthenticatedRequest(func() error {
		urlParams := make(map[string]string)
		urlParams["scope"] = "nodes"
		urlParams["format"] = "simple"

		tagsListQuery := fmt.Sprintf("%s?scope=%s&format=%s", tagsListPath, urlParams["scope"], urlParams["format"])

		allTags = make([]string, 0)
		if err = app.cli.Call(app.ctx, http.MethodGet, tagsListQuery, nil, &allTags); err != nil {
			return err
		}
		return nil
	})
	return allTags
}

const userDataPath = "/api/v2/user?accounts=true"

// GetUser returns data about the authenticated user
func (app *App) GetUser() (*model.User, error) {
	var user *model.User
	var err error
	app.AuthenticatedRequest(func() error {
		user, err = app.FetchUser(app.ctx, app.cli)
		return err
	})

	if err != nil {
		return nil, err
	}
	return user, nil
}

// FetchUser returns data about the user that cli is authenticated as, without changing the session
func (app *App) FetchUser(ctx context.Context, cli *client.Client) (*model.User, error) {
	var user model.User
	if err := cli.Call(ctx, http.MethodGet, userDataPath, nil, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

// GetDevices loads device data from the backend
func (app *App) GetDevices() {
	app.AuthenticatedRequest(func() error {
		app.deviceModel.Query.Offset = app.deviceModel.CurrentPage * app.deviceModel.Query.ItemsPerPage
		devices, err := app.cli.ListDeviceInventory(app.ctx, *app.deviceModel.Query)
		if err != nil {
			return err // Return the error so the wrapper can check for 401
		}
		app.deviceModel.DeviceData = *devices
		return nil
	})
}

const switchAccountPath = "/api/v2/switch-account"

// SwitchAccount changes the current account in use
func (app *App) SwitchAccount(accountID string) error {
	type response struct {
		AuthToken string `json:"token"`
	}

	var err error
	session := new(response)
	app.AuthenticatedRequest(func() error {
		type request struct {
			AccountID string `json:"account_id"`
		}

		authReq := &request{
			AccountID: accountID,
		}

		if err = app.cli.Call(app.ctx, http.MethodPost, switchAccountPath, authReq, session); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}

	app.cli.WithAuthToken(session.AuthToken)

	// The previous session is already gone, even if a later step fails.
	if app.user != nil {
		app.user.User.AccountID = accountID
	}

	persistErr := app.PersistLoginConfig()

	user, err := app.GetUser()
	if err != nil {
		return errors.Join(persistErr, err)
	}
	app.user = user

	return persistErr
}

// AuthenticatedRequest wraps an API call to handle 401 errors globally.
func (app *App) AuthenticatedRequest(apiCall func() error) {
	// 1. Attempt the API call
	err := apiCall()

	// 2. If valid success or non-auth error, stop here
	if err == nil {
		return
	}
	// 4. If 401, trigger the Login Dialog
	if apierror.StatusCode(err) == http.StatusUnauthorized {
		app.SetLoggedOut()
	}
}

// PersistLoginConfig saves the current login configuration to disk
func (app *App) PersistLoginConfig() error {
	clientConfig := client.LoginConfig{
		AuthToken:    app.cli.GetAuthToken(),
		RefreshToken: app.cli.GetRefreshToken(),
		BaseURL:      app.cli.GetBaseURL(),
	}

	if err := client.LoginWriteConfig(clientConfig); err != nil {
		return fmt.Errorf("failed to save login configuration: %v", err)
	}
	return nil
}
