//go:build !unix && !windows

package mediavariant

import "errors"

func freeBytes(string) (uint64, error) { return 0, errors.New("unsupported platform") }
