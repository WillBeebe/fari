// Command faritime manages a private Fari timeline. Raw records use
// little-endian timestamp, observation, decision and IEEE-754 confidence.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "faritime:", err)
		os.Exit(1)
	}
}

const usage = "faritime encode[2] | decode[2] | bench[2] FILE BLOCK REPEATS | pack RAWFILE PAGESIZE | seekbench RAWFILE PAGESIZE REPEATS | (inspect|export|sync|append -head DIGEST [-page N]|stream -head DIGEST -batch N) -memory DIR -seat NAME"

func command(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "pack", "seekbench":
		return seekCommand(args)
	case "encode", "decode", "bench", "encode2", "decode2", "bench2":
		return codecCommand(args)
	case "inspect", "export", "sync", "append", "stream":
	default:
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("faritime", flag.ContinueOnError)
	var store timeline.Store
	fs.StringVar(&store.Dir, "memory", "", "private directory")
	fs.StringVar(&store.Seat, "seat", "", "seat identity")
	var expected string
	var batch int
	var page int
	if args[0] == "append" {
		fs.IntVar(&page, "page", 0, fmt.Sprintf("write an indexed Gorilla frame with 1..%d rows per page (0 uses the original format)", timeline.MaxBlock))
	}
	if args[0] == "stream" {
		fs.IntVar(&batch, "batch", 8, fmt.Sprintf("number of events per durable acknowledgement (1..%d)", timeline.MaxBlock))
	}
	if args[0] == "append" || args[0] == "stream" {
		fs.StringVar(&expected, "head", "", "expected previous digest")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	var head timeline.Head
	var err error
	switch args[0] {
	case "stream":
		out := json.NewEncoder(os.Stdout)
		return store.Stream(expected, batch, os.Stdin, func(h timeline.Head) error { return out.Encode(h) })
	case "append":
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 32*int64(timeline.MaxBlock)+1))
		if err != nil {
			return err
		}
		rows, err := timeline.ParseRaw(raw)
		if err != nil {
			return err
		}
		var result timeline.Head
		if page == 0 {
			result, err = store.Append(expected, rows)
		} else {
			result, err = store.AppendIndexed(expected, rows, page)
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "sync":
		head, err = store.Sync(os.Stdin)
	case "inspect":
		head, err = store.Read(nil)
	case "export":
		_, err = store.Read(func(rows []timeline.Event) error { _, err := os.Stdout.Write(timeline.Raw(rows)); return err })
		return err
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(head)
}
