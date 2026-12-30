//go:build race

package client

// With the race detector, trund also says where it writes what it finds.
func init() { forTrund = append(forTrund, "GORACE") }
