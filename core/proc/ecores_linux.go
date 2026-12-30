package proc

// ECores does nothing here: a cgroup gives way without keeping its jobs on some cores (RF-25).
func ECores([]Proc, bool) {}
