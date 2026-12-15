//go:build !windows

package tray

import "errors"

const Supported = false

func Run(Menu) error { return errors.New("tray not supported on this system") }

// Alert prints a message (only Windows shows a dialog).
func Alert(title, msg string) { println(title + ": " + msg) }
