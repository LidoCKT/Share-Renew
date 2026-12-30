package main

import "os"

var version = "v1.0.3"

func main() {
	os.Exit(run(os.Args[1:]))
}
