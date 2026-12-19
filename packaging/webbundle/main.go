// Command webbundle prepares a Go source overlay containing the mygo asset ZIP.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: webbundle WEB_DIRECTORY OUTPUT_DIRECTORY")
	}
	if err := bundle(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func bundle(web, output string) error {
	var contents bytes.Buffer
	z := zip.NewWriter(&contents)
	if err := z.AddFS(os.DirFS(web)); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if _, err := fs.Stat(os.DirFS(web), "index.html"); err != nil {
		return err
	}
	generated, err := filepath.Abs(filepath.Join(output, "web_bundle.go"))
	if err != nil {
		return err
	}
	original, err := filepath.Abs("internal/httpapi/web_bundle.go")
	if err != nil {
		return err
	}
	source := "package httpapi\n\nconst webBundle = " + strconv.Quote(contents.String()) + "\n"
	if err = os.WriteFile(generated, []byte(source), 0600); err != nil {
		return err
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {original: generated}})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(output, "overlay.json"), overlay, 0600)
}
