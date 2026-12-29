package system

import (
	"errors"
	"syscall"
	"time"
)

// clone: Ubuntu's usual disk cannot do it (0008, D-4).
func clone(string, string) error { return errors.ErrUnsupported }

func changedAt(s *syscall.Stat_t) time.Time { return time.Unix(s.Ctim.Unix()) }
