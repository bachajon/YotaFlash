//go:build !windows

package ecu

import "fmt"

func openJ2534DLL(string) (Link, error) {
	return nil, fmt.Errorf("installed J2534 PassThru drivers require Windows")
}

func j2534Drivers() []Device { return nil }
