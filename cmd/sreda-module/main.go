package main

import (
	"fmt"
	"github.com/LEV7n/sreda-code/modules/testkit"
	"github.com/LEV7n/sreda-code/sdk/draft"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: sreda-module hello|resource-monitor|event-monitor")
		os.Exit(2)
	}
	m, err := testkit.Build(os.Args[1])
	if err == nil {
		err = draft.Serve(m)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
