// Stagger the verified exchanges by one bar in groups of three. Each
// exchange keeps the original notes, voices, stereo placement and tempo.
// Run these commands from the Fari checkout.
//
//	out=$(mktemp -d)
//	bin/faric run examples/six_voices/round.fari -json -wav "$out/in-order.wav" > "$out/exchanges.jsonl"
//	go -C wire run ../examples/six_voices/mix.go < "$out/exchanges.jsonl" > "$out/round.wav"
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"

	"github.com/WillBeebe/comlink/experiments/fari/wire/score"
)

func main() {
	type exchange struct {
		From, To          string
		Request, Response score.Phrase
	}
	in := json.NewDecoder(os.Stdin)
	var circle [12]exchange
	const bar = 4 * 9600 * 2 // four pulses, stereo
	var header []byte
	mix := make([]int, 16*bar+bar/2)
	le := binary.LittleEndian
	for i := range circle {
		e := &circle[i]
		if err := in.Decode(e); err != nil {
			panic(err)
		}
		if len(e.Request.Tokens) != 3 || len(e.Response.Tokens) != 3 {
			panic("expected three notes")
		}
		if i < 6 {
			if e.Response.Kind != "echo" || !slices.Equal(e.Request.Tokens, e.Response.Tokens) {
				panic("first pass must echo")
			}
		} else {
			last := circle[i-6]
			if last.From != e.From || last.To != e.To || !slices.Equal(last.Response.Tokens, e.Request.Tokens) || e.Response.Kind != "refer" {
				panic("the second pass must answer the first")
			}
		}
		fmt.Fprintln(os.Stderr, e.From, e.To, e.Request.Tokens, e.Response.Kind, e.Response.Tokens)
		var audio bytes.Buffer
		if err := score.Render(&audio, []score.Phrase{e.Request, e.Response}); err != nil {
			panic(err)
		}
		header = audio.Next(44)
		data := audio.Bytes()
		start := (i/3*4 + i%3) * bar
		for k := 0; k < len(data); k += 2 {
			mix[start+k/2] += int(int16(le.Uint16(data[k:])))
		}
	}
	peak := max(slices.Max(mix), -slices.Min(mix))
	out := make([]byte, 44+2*len(mix))
	copy(out, header)
	le.PutUint32(out[4:], uint32(len(out)-8))
	le.PutUint32(out[40:], uint32(len(out)-44))
	for i, x := range mix {
		v := math.Round(float64(x) * 29000 / float64(peak))
		le.PutUint16(out[44+i*2:], uint16(int16(v)))
	}
	if _, err := os.Stdout.Write(out); err != nil {
		panic(err)
	}
}
