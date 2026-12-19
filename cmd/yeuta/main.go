package main

import (
	"log"

	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui"
)

func main() {
	origin, source := serverOrigin()
	c, err := client.New(origin, "Yeuta "+source, source, nil)
	if err != nil {
		log.Fatal(err)
	}
	if err = ui.Run(c); err != nil {
		log.Fatal(err)
	}
}
