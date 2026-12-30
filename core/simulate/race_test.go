//go:build race

package simulate

func init() { slow = true } // the race detector makes it take twenty times longer
