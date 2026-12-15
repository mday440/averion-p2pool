// Package tray shows a Windows notification-area (system tray) icon with a
// right-click menu. On other systems Supported is false and the app keeps
// its console window instead.
package tray

// Item is one menu entry. A Label of "-" is a separator.
type Item struct {
	Label    string
	Disabled bool
	OnClick  func()
}

// Menu describes the tray icon. Items and Tooltip are called each time the
// menu opens or the tooltip refreshes, so they can reflect live status.
type Menu struct {
	Tooltip  func() string
	Items    func() []Item
	OnOpen   func() // left-click on the icon
	OnQuit   func() // called once, before Run returns (also on Windows sign-out)
	QuitText string
}
