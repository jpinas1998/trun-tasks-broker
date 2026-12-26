//go:build race

package cliente

// Con el detector de carreras, trund también dice dónde apunta lo que encuentra.
func init() { deTrund = append(deTrund, "GORACE") }
