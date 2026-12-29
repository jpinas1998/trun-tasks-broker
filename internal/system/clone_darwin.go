package system

import "golang.org/x/sys/unix"

// clone makes the disk write down the same blocks under another name: a whole folder with a single
// call. Its manual recommends going file by file, which takes ten times longer (adr/0004).
func clone(from, to string) error {
	return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW)
}
