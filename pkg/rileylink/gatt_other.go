//go:build !linux
// +build !linux

package rileylink

import "errors"

// ServeGATT needs a Linux Bluetooth adapter.
func ServeGATT(s *Server, hci int, address string) error {
	return errors.New("the RileyLink needs a Linux Bluetooth adapter: this runs on the Pi, not on a Mac")
}
