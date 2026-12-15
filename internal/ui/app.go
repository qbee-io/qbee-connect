package ui

import (
	"context"
	_ "embed" // for tray icon embedding
	"flag"
	"fmt"
	"image/color"
	"log"
	"net/http"
	"runtime"
	"sort"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"go.qbee.io/client"
	"go.qbee.io/connect/internal/apierror"
	"go.qbee.io/connect/internal/config"
	"go.qbee.io/connect/internal/model"
	"go.qbee.io/connect/internal/service"
	"go.qbee.io/connect/internal/ui/components"
	"go.qbee.io/connect/internal/ui/layouts"
	"go.qbee.io/connect/internal/ui/widgets"
)

const (
	defaultWindowWidth  = 945
	defaultWindowHeight = 600
)

// App represents the main application structure
type App struct {

	// fyneApp is the main Fyne application instance
	fyneApp fyne.App

	// mainWin is the main application window
	mainWin fyne.Window

	// cli is the authenticated qbee client
	cli *client.Client

	// ctx is the application context
	ctx context.Context

	// store is the connection store
	store *service.ConnectionStore

	// prefs is the user preferences store
	prefs *service.PreferencesStore

	// mainContent holds the main content of the application
	mainContent fyne.CanvasObject

	// tabs & active connections
	activeTabs *container.AppTabs
	activeView fyne.CanvasObject
	activeTab  *container.TabItem

	// deviceModel represents the device data model
	deviceModel *model.DeviceModel

	// deviceList is the table widget displaying devices
	deviceList *widget.Table

	// pageInfoLabel displays pagination information
	pageInfoLabel *widget.Label

	// loadingOverlay is the overlay shown during loading operations
	loadingOverlay *fyne.Container

	// loadingProgressBar indicates loading progress
	loadingProgressBar *widget.ProgressBarInfinite

	// mainWindowVisible indicates if the main window is currently visible
	mainWindowVisible atomic.Bool

	// accountSwitcher allows switching between tenant accounts the user has access to
	accountSwitcher *fyne.Container

	// userData
	user *model.User

	// icon contains the application icon data
	icon []byte
}

// NewApp initializes the main application structure
func NewApp(icon []byte) *App {

	// read flags for base URL override
	var baseURLFlag = flag.String("base-url", "", "Override the default base URL")
	flag.Parse()

	baseURL := *baseURLFlag

	ctx := context.Background()

	a := app.New()
	w := a.NewWindow("qbee-connect - qbee.io")

	if len(icon) > 0 {
		w.SetIcon(fyne.NewStaticResource("icon", icon))
	}

	store, err := service.NewConnectionStore(a.Storage())
	if err != nil {
		log.Fatalln("failed to initialize connection store:", err)
	}

	prefs, err := service.NewPreferencesStore(a.Storage())
	if err != nil {
		log.Fatalln("failed to initialize preferences store:", err)
	}

	cli, err := client.LoginGetAuthenticatedClient(ctx)
	if err != nil {
		cli = client.New()
	}

	if baseURL != "" && baseURL != cli.GetBaseURL() {
		cli = client.New().WithBaseURL(baseURL)
	}

	version := a.Metadata().Version
	if version == "" {
		version = config.DefaultVersion
	}

	client.UserAgent = fmt.Sprintf("qbee-connect/%s (%s/%s)", version, runtime.GOOS, runtime.GOARCH)

	return &App{
		fyneApp:       a,
		mainWin:       w,
		cli:           cli,
		ctx:           ctx,
		store:         store,
		prefs:         prefs,
		deviceModel:   model.NewDeviceModel(),
		pageInfoLabel: widget.NewLabel("Page 1 / 1"),
		icon:          icon,
	}
}

// GetDeviceModel returns the device model
func (app *App) GetDeviceModel() *model.DeviceModel { return app.deviceModel }

// GetStore returns the connection store
func (app *App) GetStore() *service.ConnectionStore { return app.store }

// GetPreferences returns the user preferences store
func (app *App) GetPreferences() *service.PreferencesStore { return app.prefs }

// GetClient returns the authenticated client
func (app *App) GetClient() *client.Client { return app.cli }

// GetContext returns the application context
func (app *App) GetContext() context.Context { return app.ctx }

// GetWindow returns the main application window
func (app *App) GetWindow() fyne.Window { return app.mainWin }

// ShowConnectDialog displays the connection dialog for a device
func (app *App) ShowConnectDialog(item *client.InventoryListItem) {
	components.NewConnectDialog(app, item).Show()
}

// ShowInfoDialog displays the device information dialog
func (app *App) ShowInfoDialog(item *client.InventoryListItem) {
	components.NewDeviceInfoDialog(app, item).Show()
}

// DisplayError shows an error notification
func (app *App) DisplayError(title, content string) {
	app.fyneApp.SendNotification(&fyne.Notification{Title: title, Content: content})
}

// Run starts the application
func (app *App) Run() {
	app.MakeTray()
	app.deviceList = components.NewDeviceTable(app)

	menu := components.MakeMenu(app)
	app.mainWin.SetMainMenu(menu)

	filterActive := widget.NewCheck("Open tunnels on page", func(checked bool) {
		app.deviceModel.ActiveTunnelsOnly = checked
		app.RedrawDeviceList()
	})

	setItemsPerPage := widget.NewSelect([]string{"10", "25", "50", "100"}, func(selected string) {
		var pp int
		if _, err := fmt.Sscanf(selected, "%d", &pp); err != nil {
			app.DisplayError("Invalid Selection", "Please select a valid number of items per page.")
			return
		}

		app.deviceModel.CurrentPage = 0
		app.deviceModel.Query.ItemsPerPage = pp

		app.RefreshUI()

	})
	setItemsPerPage.SetSelected("10")

	app.accountSwitcher = container.NewHBox()
	prevButton := widgets.NewButtonPointer("", func() {
		if app.deviceModel.CurrentPage > 0 {
			app.deviceModel.CurrentPage--
			app.RefreshUI()
		}
	})
	prevButton.SetIcon(theme.NavigateBackIcon())

	nextButton := widgets.NewButtonPointer("", func() {
		if app.deviceModel.CurrentPage < app.deviceModel.TotalPages()-1 {
			app.deviceModel.CurrentPage++
			app.RefreshUI()
		}
	})
	nextButton.SetIcon(theme.NavigateNextIcon())

	pagination := container.NewHBox(
		app.accountSwitcher,
		layout.NewSpacer(),
		widget.NewLabel("Items per page:"),
		setItemsPerPage,
		filterActive,
		prevButton,
		app.pageInfoLabel,
		nextButton,
	)

	if err := app.SetLoggedIn(); err != nil {
		// Not logged in yet, show login dialog
		components.NewLoginDialog(app)
	}

	searchBar := components.NewSearchBar(app)

	content := container.NewBorder(
		searchBar,
		pagination, nil, nil,
		container.New(&layouts.RatioLayout{Table: app.deviceList}, app.deviceList),
	)

	// Loading Overlay
	app.loadingProgressBar = widget.NewProgressBarInfinite()
	overlay := canvas.NewRectangle(color.NRGBA{0, 0, 0, 180})

	inputBlocker := layouts.NewBlocker()
	overlayContainer := container.NewStack(overlay, container.NewCenter(container.NewVBox(widget.NewLabel("Loading..."), app.loadingProgressBar)))

	app.loadingOverlay = container.NewStack(inputBlocker, overlayContainer)

	// Initial hide of loading overlay, stop the progress bar to avoid CPU usage
	app.loadingProgressBar.Stop()
	app.loadingOverlay.Hide()

	// Build tabs: Devices + Active (count)
	app.activeView = components.NewActiveConnections(app)
	app.activeTab = container.NewTabItem("Active (0)", container.NewVScroll(app.activeView))
	devicesTab := container.NewTabItem("Devices", content)
	app.activeTabs = container.NewAppTabs(devicesTab, app.activeTab)
	app.activeTabs.SetTabLocation(container.TabLocationTop)
	// Initial title update
	count := len(app.store.SnapshotActive())
	app.activeTab.Text = fmt.Sprintf("Active (%d)", count)

	app.mainContent = container.NewStack(app.activeTabs, app.loadingOverlay)
	app.mainWin.SetContent(app.mainContent)

	app.mainWin.SetCloseIntercept(func() { app.mainWindowVisible.Store(false); app.mainWin.Hide() })
	app.mainWin.Resize(fyne.NewSize(defaultWindowWidth, defaultWindowHeight))
	app.mainWin.CenterOnScreen()

	// Initial data load
	app.fyneApp.Lifecycle().SetOnStarted(func() {
		app.mainWindowVisible.Store(true)
		app.RefreshUI()
	})

	app.mainWin.ShowAndRun()
}

// RefreshUI refreshes the UI with device data
func (app *App) RefreshUI() {
	app.LoadDevicesAndRefreshUI(true)
}

// RefreshUINoLoad refreshes the UI without loading device data
func (app *App) RefreshUINoLoad() {
	app.LoadDevicesAndRefreshUI(false)
}

// LoadDevicesAndRefreshUI refreshes the UI, fetching device data first if loadDevices is true
func (app *App) LoadDevicesAndRefreshUI(loadDevices bool) {
	// If the main window is not visible, skip the refresh
	if !app.mainWindowVisible.Load() {
		return
	}

	if app.user == nil {
		loginBtn := widgets.NewButtonPointer("Log In", func() {
			components.NewLoginDialog(app)
		})
		loginContainer := container.NewCenter(loginBtn)
		app.mainWin.SetContent(loginContainer)
		return
	}

	app.mainWin.SetContent(app.mainContent)

	// Start the loading indicator
	app.loadingProgressBar.Start()
	app.loadingOverlay.Show()

	// Load device data in a separate goroutine
	go func() {
		defer fyne.Do(func() {

			components.UpdateActiveConnectionsView(app, app.activeView)

			// Update active connections count in tab title
			count := len(app.store.SnapshotActive())
			app.activeTab.Text = fmt.Sprintf("Active (%d)", count)
			app.activeTabs.Refresh()

			app.RedrawDeviceList()

			// Stop loading indicator to avoid CPU usage
			app.loadingProgressBar.Stop()
			app.loadingOverlay.Hide()

		})

		if !loadDevices {
			return
		}
		app.GetDevices()
	}()
}

// RedrawDeviceList applies current filters and refreshes the device list UI
func (app *App) RedrawDeviceList() {

	//app.deviceModel.FilteredData = app.deviceModel.DeviceData
	var filtered []client.InventoryListItem

	if app.deviceModel.ActiveTunnelsOnly {
		for _, item := range app.deviceModel.FilteredData.Items {
			if _, ok := app.store.GetActive(item.NodeID); ok {
				filtered = append(filtered, item)
			}
		}
	} else {
		filtered = app.deviceModel.DeviceData.Items
	}

	// Determine if we need to scroll to top if the new filtered list is smaller
	// than the previous one
	if len(filtered) < len(app.deviceModel.FilteredData.Items) {
		app.deviceList.ScrollToTop()
	}

	app.deviceModel.FilteredData.Items = filtered
	app.pageInfoLabel.SetText(fmt.Sprintf("Page %d / %d", app.deviceModel.CurrentPage+1, app.deviceModel.TotalPages()))

	app.deviceList.Refresh()
}

// MakeTray creates a system tray icon with menu
func (app *App) MakeTray() {
	if desk, ok := app.fyneApp.(desktop.App); ok && len(app.icon) > 0 {
		menu := fyne.NewMenu("qbee-connect",
			fyne.NewMenuItem("Show", func() { app.mainWin.Show() }),
			fyne.NewMenuItem("Quit", func() { app.fyneApp.Quit() }),
		)
		desk.SetSystemTrayIcon(fyne.NewStaticResource("icon", app.icon))
		desk.SetSystemTrayMenu(menu)
	}
}

// SetSearchQuery sets the search query and refreshes the UI
func (app *App) SetSearchQuery(query client.InventoryListSearch) {
	app.deviceModel.Query.Search = query
	app.deviceModel.CurrentPage = 0
	app.RefreshUI()
}

// GetFyneApp returns the underlying Fyne application instance
func (app *App) GetFyneApp() fyne.App {
	return app.fyneApp
}

// SetLoggedOut clears the user data
func (app *App) SetLoggedOut() {
	app.user = nil
}

// SetLoggedIn sets the user data after successful login
func (app *App) SetLoggedIn() error {
	previous := app.user
	user, err := app.GetUser()
	if err != nil {
		app.user = previous
		return err
	}
	app.SetUser(user)
	return nil
}

// SetUser sets the signed-in user and the views that depend on it
func (app *App) SetUser(user *model.User) {
	app.user = user

	app.deviceModel.InitDeviceSortKey(user.User.HostName)

	fyne.Do(func() {
		app.accountSwitcher.Objects = app.makeAccountSwitcher(user)
		app.accountSwitcher.Refresh()
	})
}

func (app *App) makeAccountSwitcher(user *model.User) []fyne.CanvasObject {
	if len(user.Accounts) < 2 {
		return nil
	}

	accountMap := make(map[string]string)
	accountSelector := make([]string, 0)

	defaultAccount := ""
	for _, acc := range user.Accounts {
		accountSelector = append(accountSelector, acc.Name)
		accountMap[acc.Name] = acc.ID
		if user.User.AccountID == acc.ID {
			defaultAccount = acc.Name
		}
	}

	sort.Strings(accountSelector)

	accountSwitchSelect := widget.NewSelect(accountSelector, nil)
	accountSwitchSelect.SetSelected(defaultAccount)
	accountSwitchSelect.OnChanged = func(selected string) {
		if selected == "" {
			return
		}

		id, ok := accountMap[selected]
		if !ok {
			app.DisplayError("Account Switch Error", "Selected account not found.")
			return
		}

		if app.user == nil {
			app.RefreshUI()
			return
		}

		previousID := app.user.User.AccountID
		if id == previousID {
			// No change
			return
		}

		if err := app.SwitchAccount(id); err != nil {
			app.handleSwitchError(accountSwitchSelect, previousID, id, selected, err)
			return
		}

		app.RefreshUI()
	}

	return []fyne.CanvasObject{
		widget.NewLabel("Account:"),
		accountSwitchSelect,
	}
}

func (app *App) handleSwitchError(sel *widget.Select, previousID, wantedID, wantedName string, err error) {
	msg := apierror.Message(err)

	if app.user == nil {
		app.RefreshUI()
		app.showMessage("Account Switch Error", msg)
		return
	}

	currentID := app.user.User.AccountID
	// Names are not unique, so the callback could start another switch.
	onChanged := sel.OnChanged
	sel.OnChanged = nil
	sel.SetSelected(app.accountName(currentID))
	sel.OnChanged = onChanged

	if currentID != previousID {
		// The switch went through but a later step failed.
		app.RefreshUI()
		app.showMessage("Account Switch Error", msg)
		return
	}

	if apierror.StatusCode(err) != http.StatusForbidden {
		app.showMessage("Account Switch Error", msg)
		return
	}

	d := dialog.NewCustomConfirm("Account Switch Refused", "Sign in to "+wantedName, "Cancel",
		wrappedLabel(msg),
		func(signIn bool) {
			if !signIn {
				return
			}
			components.NewAccountLoginDialog(app, wantedName, func() {
				app.checkSignedInAccount(wantedID, wantedName)
			})
		}, app.mainWin)
	d.Resize(fyne.NewSize(450, 200))
	d.Show()
}

func (app *App) checkSignedInAccount(wantedID, wantedName string) {
	if app.user == nil || app.user.User.AccountID == wantedID {
		return
	}
	app.showMessage("Signed In to Another Account", fmt.Sprintf(
		"You are signed in to %s, not %s. To use %s, switch to it in your browser first, then select it here again.",
		app.accountName(app.user.User.AccountID), wantedName, wantedName))
}

func (app *App) accountName(id string) string {
	if app.user != nil {
		for _, acc := range app.user.Accounts {
			if acc.ID == id {
				return acc.Name
			}
		}
	}
	return id
}

func (app *App) showMessage(title, msg string) {
	d := dialog.NewCustom(title, "OK", wrappedLabel(msg), app.mainWin)
	d.Resize(fyne.NewSize(450, 200))
	d.Show()
}

func wrappedLabel(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	return label
}

const deviceNameAttribute = "device_name"

// GetDeviceTitle returns Attributes.DeviceName when the user is configured
// to use "device_name" and the device name is set; otherwise it returns Title.
func (app *App) GetDeviceTitle(item *client.InventoryListItem) string {
	title := item.Title
	if app.user == nil {
		return title
	}

	if app.user.User.HostName != deviceNameAttribute {
		return title
	}

	if item.Attributes.DeviceName == "" {
		return title
	}

	return item.Attributes.DeviceName
}
