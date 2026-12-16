package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

func codecCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("missing codec command")
	}
	name, v2 := strings.CutSuffix(args[0], "2")
	codec := blockCodec{timeline.Encode, timeline.Decode}
	if v2 {
		codec = blockCodec{timeline.EncodeV2, timeline.DecodeV2}
	}
	if len(args) == 4 && name == "bench" {
		block, err := strconv.Atoi(args[2])
		if err != nil || block < 1 || block > timeline.MaxBlock {
			return fmt.Errorf("block size must be 1..%d", timeline.MaxBlock)
		}
		repeats, err := strconv.Atoi(args[3])
		if err != nil || repeats < 1 {
			return errors.New("positive repeat count required")
		}
		return codec.bench(args[1], block, repeats)
	}
	if len(args) != 1 || (name != "encode" && name != "decode") {
		return errors.New("expected encode, decode or bench FILE BLOCK_SIZE REPEATS")
	}
	// Worst case per additional event: 74 time bits (v2), three 78-bit columns.
	limit := timeline.MaxBlock * 39
	input, err := io.ReadAll(io.LimitReader(os.Stdin, int64(limit)+1))
	if err != nil {
		return err
	}
	if len(input) > limit {
		return errors.New("oversized block")
	}
	var result []byte
	if name == "encode" {
		events, err := timeline.ParseRaw(input)
		if err != nil {
			return err
		}
		result, err = codec.encode(events)
		if err != nil {
			return err
		}
	} else {
		events, err := codec.decode(input)
		if err != nil {
			return err
		}
		result = timeline.Raw(events)
	}
	_, err = os.Stdout.Write(result)
	return err
}

var (
	encodedSink []byte
	decodedSink []timeline.Event
)

type blockCodec struct {
	encode func([]timeline.Event) ([]byte, error)
	decode func([]byte) ([]timeline.Event, error)
}

func (codec blockCodec) bench(path string, block, repeats int) error {
	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	events, err := timeline.ParseRaw(raw)
	if err != nil {
		return err
	}
	report := struct {
		Events int     `json:"events"`
		Bytes  int     `json:"bytes"`
		Encode []int64 `json:"encode_ns"`
		Decode []int64 `json:"decode_ns"`
	}{Events: len(events)}
	var blocks [][]byte
	for i := 0; i < len(events); i += block {
		end := min(i+block, len(events))
		buf, err := codec.encode(events[i:end])
		if err != nil {
			return err
		}
		roundtrip, err := codec.decode(buf)
		if err != nil {
			return err
		}
		if !bytes.Equal(timeline.Raw(roundtrip), raw[i*32:end*32]) {
			return fmt.Errorf("round trip mismatch at block %d", len(blocks))
		}
		report.Bytes += len(buf)
		blocks = append(blocks, buf)
	}
	for trial := 0; trial <= repeats; trial++ {
		start := time.Now()
		for i := 0; i < len(events); i += block {
			encodedSink, err = codec.encode(events[i:min(i+block, len(events))])
			if err != nil {
				return err
			}
		}
		enc := time.Since(start)
		start = time.Now()
		for _, buf := range blocks {
			decodedSink, err = codec.decode(buf)
			if err != nil {
				return err
			}
		}
		dec := time.Since(start)
		if trial != 0 {
			report.Encode = append(report.Encode, enc.Nanoseconds())
			report.Decode = append(report.Decode, dec.Nanoseconds())
		}
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
