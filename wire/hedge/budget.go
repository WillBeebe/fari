package hedge

import (
	"errors"
	"fmt"
	"math/bits"

	"github.com/WillBeebe/fari/wire/limits"
)

// Budget holds the pre-run actor and ticket reservation derived from the hedge
// shape against limits.V1.
type Budget struct {
	Actors     int
	MaxRounds  int
	MaxTickets int
}

// ReserveBudget checks actor and ticket worst-case bounds with uint64 overflow
// checks against limits.V1.Actors (16384) and limits.V1.Tickets (65536).
// Actor count includes the conductor and judge plus every voice across
// tierVoices. Worst-case rounds are 1 + keep*(depth-1), and each round budgets
// max(tierVoices)+1 tickets (voices asked plus one judge exchange).
func ReserveBudget(tierVoices []int, keep, depth int) (Budget, error) {
	if len(tierVoices) < 1 {
		return Budget{}, errors.New("ladder must declare at least 1 tier")
	}
	if keep < 1 {
		return Budget{}, fmt.Errorf("keep must be >= 1, got %d", keep)
	}
	if depth < 1 {
		return Budget{}, fmt.Errorf("depth must be >= 1, got %d", depth)
	}

	actors := uint64(2) // conductor + judge
	var maxVoices uint64
	for i, n := range tierVoices {
		if n < 1 {
			return Budget{}, fmt.Errorf("tier %d must have at least 1 voice, got %d", i, n)
		}
		nu := uint64(n)
		if nu > maxVoices {
			maxVoices = nu
		}
		sum, carry := bits.Add64(actors, nu, 0)
		if carry != 0 || sum > uint64(limits.V1.Actors) {
			return Budget{}, fmt.Errorf("hedge actors exceed limits.V1.Actors (%d)", limits.V1.Actors)
		}
		actors = sum
	}

	hi, prod := bits.Mul64(uint64(keep), uint64(depth-1))
	if hi != 0 {
		return Budget{}, fmt.Errorf("hedge rounds overflow limits.V1.Tickets (%d)", limits.V1.Tickets)
	}
	rounds, carry := bits.Add64(1, prod, 0)
	if carry != 0 {
		return Budget{}, fmt.Errorf("hedge rounds overflow limits.V1.Tickets (%d)", limits.V1.Tickets)
	}

	perRound, carry := bits.Add64(maxVoices, 1, 0)
	if carry != 0 {
		return Budget{}, fmt.Errorf("round ticket count overflows limits.V1.Tickets (%d)", limits.V1.Tickets)
	}
	hi, tickets := bits.Mul64(rounds, perRound)
	if hi != 0 || tickets > uint64(limits.V1.Tickets) {
		return Budget{}, fmt.Errorf("worst-case tickets %d exceed limits.V1.Tickets (%d)", tickets, limits.V1.Tickets)
	}

	return Budget{
		Actors:     int(actors),
		MaxRounds:  int(rounds),
		MaxTickets: int(tickets),
	}, nil
}

// ReserveConfigBudget validates cfg's ladder and shape and returns its Budget.
func ReserveConfigBudget(cfg Config) (Budget, error) {
	if len(cfg.Ladder) < 1 {
		return Budget{}, errors.New("ladder must declare at least 1 tier")
	}
	sizes := make([]int, len(cfg.Ladder))
	for i, tier := range cfg.Ladder {
		if len(tier.Voices) < 1 {
			return Budget{}, fmt.Errorf("tier %d (%q) has no voices", i, tier.Name)
		}
		for j, v := range tier.Voices {
			if v == nil {
				return Budget{}, fmt.Errorf("tier %d (%q) voice %d is nil", i, tier.Name, j)
			}
		}
		sizes[i] = len(tier.Voices)
	}
	return ReserveBudget(sizes, cfg.Keep, cfg.Depth)
}
