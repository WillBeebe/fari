package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

func seekCommand(args []string) error {
	if (len(args) != 3 || args[0] != "pack") && (len(args) != 4 || args[0] != "seekbench") {
		return errors.New("expected pack RAWFILE PAGESIZE or seekbench RAWFILE PAGESIZE REPEATS")
	}
	page, err := strconv.Atoi(args[2])
	if err != nil || page < 1 || page > timeline.MaxBlock {
		return fmt.Errorf("page size must be 1..%d", timeline.MaxBlock)
	}
	repeats := 0
	if args[0] == "seekbench" {
		repeats, err = strconv.Atoi(args[3])
		if err != nil || repeats <= 0 {
			return errors.New("positive repeat count required")
		}
	}
	var r io.Reader = os.Stdin
	if args[1] != "-" {
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	const limit = 32 * timeline.MaxIndexRows
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("too many indexed rows")
	}
	rows, err := timeline.ParseRaw(raw)
	if err != nil {
		return err
	}
	if args[0] == "pack" {
		data, err := timeline.Pack(rows, page)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	}
	return seekBench(rows, page, repeats)
}

type seekReport struct {
	Events  int     `json:"events"`
	Page    int     `json:"page"`
	Bytes   int     `json:"bytes"`
	Queries int     `json:"queries"`
	Hits    int     `json:"hits"`
	Decoded int     `json:"decoded"`
	Pack    []int64 `json:"pack_ns"`
	Open    []int64 `json:"open_ns"`
	Lookup  []int64 `json:"lookup_ns"`
	Full    []int64 `json:"full_ns"`
	Hot     []int64 `json:"hot_ns"`
}

// Retain the latest result of each benchmark outside the measured operation.
var (
	seekPacked  []byte
	seekOpened  *timeline.Index
	seekDecoded []timeline.Event
	seekEvent   timeline.Event
	seekFound   bool
	seekWork    int
)

// SplitMix64(k) avoids aliasing a fixed query stride with periodic inputs.
// Use the exact same wrapping arithmetic in Rust and the reference runner.
func seekSample(k, n int) int {
	z := uint64(k) + 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return int((z ^ (z >> 31)) % uint64(n))
}

func seekBench(rows []timeline.Event, page, repeats int) error {
	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)
	data, err := timeline.Pack(rows, page)
	if err != nil {
		return err
	}
	index, err := timeline.OpenIndex(data)
	if err != nil {
		return err
	}
	all, work, err := index.Range(0, len(rows))
	if err != nil || work != len(rows) || !bytes.Equal(timeline.Raw(all), timeline.Raw(rows)) {
		return errors.New("full decode failed verification")
	}
	var keys [256]uint64
	for i := range keys {
		keys[i] = rows[seekSample(i, len(rows))].Observation
		if i%4 == 3 {
			keys[i] ^= 1 << 63
		}
	}
	report := seekReport{Events: len(rows), Page: page, Bytes: len(data), Queries: len(keys)}
	// Reference answers use insertion order alone, independent of fingerprints.
	wanted := make(map[uint64]bool, len(keys))
	for _, key := range keys {
		wanted[key] = true
	}
	reference := make(map[uint64]timeline.Event, len(keys))
	for _, e := range rows {
		if wanted[e.Observation] {
			reference[e.Observation] = e
		}
	}
	for i, key := range keys {
		want, hit := reference[key]
		got, ok, decoded, err := index.Latest(key)
		hot, found, hotErr := index.LatestHot(key, all)
		if err != nil || hotErr != nil || ok != hit || found != hit || got != want || hot != want ||
			math.Float64bits(got.Confidence) != math.Float64bits(want.Confidence) || math.Float64bits(hot.Confidence) != math.Float64bits(want.Confidence) {
			return fmt.Errorf("lookup %d failed verification", i)
		}
		if hit {
			report.Hits++
		}
		report.Decoded += decoded
	}
	for trial := 0; trial <= repeats; trial++ {
		start := time.Now()
		seekPacked, err = timeline.Pack(rows, page)
		pack := time.Since(start)
		if err != nil {
			return err
		}
		start = time.Now()
		seekOpened, err = timeline.OpenIndex(data)
		open := time.Since(start)
		if err != nil {
			return err
		}
		start = time.Now()
		total := 0
		for _, key := range keys {
			seekEvent, seekFound, work, err = index.Latest(key)
			if err != nil {
				return err
			}
			total += work
		}
		seekWork = total
		lookup := time.Since(start)
		start = time.Now()
		seekDecoded, _, err = index.Range(0, index.Len())
		full := time.Since(start)
		if err != nil {
			return err
		}
		start = time.Now()
		for _, key := range keys {
			seekEvent, seekFound, err = index.LatestHot(key, all)
			if err != nil {
				return err
			}
		}
		hot := time.Since(start)
		if trial != 0 {
			report.Pack = append(report.Pack, pack.Nanoseconds())
			report.Open = append(report.Open, open.Nanoseconds())
			report.Lookup = append(report.Lookup, lookup.Nanoseconds())
			report.Full = append(report.Full, full.Nanoseconds())
			report.Hot = append(report.Hot, hot.Nanoseconds())
		}
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
