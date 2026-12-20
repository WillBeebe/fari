// Offline comparison against the pre-migration host rules. No live actors,
// network traffic, or production imports other than the rebuilt libraries.
package main

import (
	"fmt"
	"math"

	"github.com/WillBeebe/fari/wire/checked"
	"github.com/WillBeebe/fari/wire/legacy"
)

func main() {
	for voters := uint64(0); voters <= 9; voters++ {
		for _, required := range []uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, math.MaxUint64} {
			want := voters >= required
			invalid := required == 0 || required > 9
			a, ae := legacy.Quorum(voters, required)
			b, be := checked.Quorum(voters, required)
			if ae != nil || a != want || (be != nil) != invalid || b != (!invalid && want) {
				panic(fmt.Sprintf("voters=%d required=%d legacy=%t/%v checked=%t/%v", voters, required, a, ae, b, be))
			}
			fmt.Printf("%d/%d legacy=%t checked=%t refused=%t\n", voters, required, a, b, be != nil)
		}
		veto, err := checked.Veto(voters)
		if err != nil || veto != (voters != 0) {
			panic(fmt.Sprintf("support=%d veto=%t/%v", voters, veto, err))
		}
		fmt.Printf("support=%d veto=%t\n", voters, veto)
	}
	for bits := range 4 {
		which, empty := bits&1 != 0, bits&2 != 0
		counted, err := legacy.Counted(which, empty)
		if err != nil || counted != (!which || !empty) {
			panic(fmt.Sprintf("which=%t empty=%t counted=%t/%v", which, empty, counted, err))
		}
		fmt.Printf("which=%t empty=%t counted=%t\n", which, empty, counted)
	}
}
