package client

import "os"

// watchPipe gives what says whether something has been put into a pipe since now, whether or not
// anybody has read it; nil if it cannot be known.
func watchPipe(f *os.File) func() bool {
	before, err := f.Stat()
	if err != nil {
		return nil
	}
	return func() bool {
		st, err := f.Stat()
		return err != nil || !st.ModTime().Equal(before.ModTime())
	}
}
