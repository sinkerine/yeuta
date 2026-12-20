// Command devphotos seeds the temporary development library with synthetic ARWs.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/sinkerine/yeuta/tests/fixtures"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: devphotos ROOT")
	}
	for seed := uint64(1); seed <= 3; seed++ {
		data, err := fixtures.SyntheticARW(seed, fixtures.ValidARW)
		if err != nil {
			log.Fatal(err)
		}
		name := filepath.Join(os.Args[1], fmt.Sprintf("generated-%02d.arw", seed))
		if err := os.WriteFile(name, data, 0600); err != nil {
			log.Fatal(err)
		}
	}
}
