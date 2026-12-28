//go:build race

package client

// Con el detector de carreras, trund también dice dónde apunta lo que encuentra.
func init() { forTrund = append(forTrund, "GORACE") }
