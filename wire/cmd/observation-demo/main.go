// Command observation-demo replays the same cue and PCM16 against two
// synthetic video clips. Only the order of the light frames changes.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"log"
	"math"
	"os"
	"sync"

	"github.com/WillBeebe/fari/wire/internal/observation"
)

func light(value uint8) image.Image {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = value
	}
	return img
}

func main() {
	trace := flag.Bool("trace", false, "emit NDJSON measurements for observation-replay")
	flag.Parse()
	var silence, tone observation.AudioBlock
	for i := range tone.Frames {
		tone.Frames[i][0] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	for i, clip := range [][2]uint8{{32, 224}, {224, 32}} {
		epoch := uint64(i + 1)
		produce := func(in chan<- observation.Event) {
			defer close(in)
			// Only lane-local order is fixed. End follows all four producers.
			var lanes sync.WaitGroup
			lanes.Go(func() { in <- observation.Cue(epoch, "together") })
			lanes.Go(func() { in <- observation.Still(epoch, light(128)) })
			lanes.Go(func() {
				in <- observation.MeasureAudio(epoch, 0, silence)
				in <- observation.MeasureAudio(epoch, 1, tone)
			})
			lanes.Go(func() {
				in <- observation.Video(epoch, 0, light(clip[0]))
				in <- observation.Video(epoch, 1, light(clip[1]))
			})
			lanes.Wait()
			in <- observation.End(epoch)
		}
		in, out := observation.Open(context.Background(), epoch)
		t := observation.Trace{Epoch: epoch}
		// Forward exactly the observed order to the live actor and drain
		// its replies concurrently, including in trace mode.
		arrivals := make(chan observation.Event)
		go produce(arrivals)
		go func() {
			defer close(in)
			for e := range arrivals {
				in <- e
				if *trace {
					t.Events = append(t.Events, observation.MeasurementOf(e))
				}
			}
		}()
		var verdict string
		for r := range out {
			if r.Err != nil {
				log.Fatal(r.Err)
			}
			verdict = r.Verdict
		}
		if verdict == "" {
			log.Fatal("missing verdict at end of observation")
		}
		if *trace {
			if err := json.NewEncoder(os.Stdout).Encode(t); err != nil {
				log.Fatal(err)
			}
			continue
		}
		fmt.Printf("cue=together  audio=[silence tone]  reference=128  video=%v  verdict=%s\n", clip, verdict)
	}
}
