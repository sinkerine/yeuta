package main

import (
	"log"

	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui"
	"github.com/sinkerine/yeuta/ui/library"
)

func main() {
	origin, source := serverOrigin()
	c, err := client.New(origin, "Yeuta "+source, source, nil)
	if err != nil {
		log.Fatal(err)
	}
	if id, identityErr := persistentClientID(c.ID()); identityErr != nil {
		log.Printf("Cannot persist undo history ownership: %v", identityErr)
	} else if c, err = client.NewWithIdentity(origin, "Yeuta "+source, source, id, nil); err != nil {
		log.Fatal(err)
	}
	drops := &library.FileDrops{}
	defer installFileDrops(c, drops)()
	if err = ui.Run(c, drops); err != nil {
		log.Fatal(err)
	}
}
