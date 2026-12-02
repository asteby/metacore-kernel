//go:build unix

package mediavariant

import "golang.org/x/sys/unix"

// freeBytes reports the space available to unprivileged writers on the volume of dir.
func freeBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
