package system

import "errors"

// clone: Ubuntu's usual disk cannot do it (0008, D-4).
func clone(string, string) error { return errors.ErrUnsupported }
