// Command sunlight is the Moonshine companion service.
package main

import (
	"fmt"
	"os"

	"github.com/NicolasGuilloux/sunlight/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("sunlight", version.Version)
		return
	}
	fmt.Fprintln(os.Stderr, "sunlight: not implemented yet")
	os.Exit(1)
}
