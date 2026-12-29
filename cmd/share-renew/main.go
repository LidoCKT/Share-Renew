package main

import "os"

var version = "v1.0.2"

func main() {
	os.Exit(run(os.Args[1:]))
}
