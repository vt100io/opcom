// opcom is the control center for a fleet: every machine's health, the apps
// unit runs on it, and Punchcard's builds and audits, in one terminal UI.
//
//	opcom                         # the tailnet as it is, nothing to compare with
//	opcom -fleet fleet.json       # compared with what you declared
//	go run ./infra fleet | opcom -fleet -
//	opcom -fleet fleet.json -text # the inventory as a table, once
//
// The fleet file is JSON:
//
//	{"machines": [{"host": "vt100"}, {"tag": "web"}], "punchcard": "vt100:8081"}
//
// opcom only asks: HTTP GET to each machine's unit-status and to Punchcard,
// over the tailnet. It needs no SSH and no secrets.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/vt100io/opcom"
	"github.com/vt100io/opcom/tailnet"
	"github.com/vt100io/opcom/tui"
)

func main() {
	fleetPath := flag.String("fleet", "", "the declared fleet as JSON: a file, or - for stdin")
	text := flag.Bool("text", false, "print the inventory once instead of opening the control center")
	flag.Parse()

	fleet, err := readFleet(*fleetPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "opcom:", err)
		os.Exit(2)
	}
	args := flag.Args()
	if *text {
		args = append(args, "-text")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := tui.Main(ctx, tailnet.LocalDaemon(), fleet, args); err != nil {
		fmt.Fprintln(os.Stderr, "opcom:", err)
		os.Exit(1)
	}
}

func readFleet(path string) (opcom.Fleet, error) {
	var fleet opcom.Fleet
	if path == "" {
		return fleet, nil
	}
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return fleet, err
		}
		defer f.Close()
		r = f
	}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields() // a misspelled key would silently declare nothing
	if err := dec.Decode(&fleet); err != nil {
		return fleet, fmt.Errorf("read fleet %s: %w", path, err)
	}
	for i, m := range fleet.Machines {
		if (m.Host == "") == (m.Tag == "") {
			return fleet, fmt.Errorf("fleet %s: machine %d needs exactly one of host and tag", path, i)
		}
	}
	return fleet, nil
}
