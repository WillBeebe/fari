package main

import (
	"fmt"

	"example.org/replay/audio"
	"example.org/replay/policy"
	"example.org/replay/votes"
)

func main() {
	for _, n := range []policy.Vote{1, 2, 9, 10} {
		for _, which := range []bool{false, true} {
			ok, err := votes.Counted(n, which, true)
			fmt.Printf("votes=%d which=%t empty=true counted=%t refused=%t\n", n, which, ok, err != nil)
		}
	}
	var clip policy.Clip
	clip.Frames[0][0], clip.Frames[319][0] = -32768, 32767
	got, err := audio.EchoChunk(clip)
	fmt.Printf("pcm identical=%t refused=%t\n", got == clip, err != nil)
	for _, text := range []string{"", "cue", "\t", "123456789"} {
		ok, err := audio.HasPair("start", text)
		fmt.Printf("cue=%q pair=%t refused=%t\n", text, ok, err != nil)
	}
}
