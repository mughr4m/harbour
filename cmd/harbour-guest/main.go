// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Command harbour-guest is the small helper that Harbour places inside each
// virtual machine. It keeps the machine alive, unpacks the code, runs steps and
// carries traffic to the network gate on the host. The host never trusts
// anything it reports.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fail("a command is missing")
	}
	var err error
	args := os.Args[2:]
	switch os.Args[1] {
	case "hold":
		err = hold(args)
	case "unpack":
		err = unpack(args, os.Stdin)
	case "pack":
		err = pack(args, os.Stdout)
	case "add":
		err = add(args, os.Stdin)
	case "collect":
		err = collect(args, os.Stdout)
	case "output":
		err = output(args, os.Stdout)
	case "discard":
		err = discard(args)
	case "relay":
		err = relay(args)
	case "step":
		err = step(args)
	case "user":
		err = user(args)
	case "sweep":
		err = sweep(args)
	case "killed":
		fmt.Println(killed())
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "harbour-guest:", message)
	os.Exit(125)
}
