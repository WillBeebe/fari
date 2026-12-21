package notation

import (
	"errors"
	"fmt"
)

// A sound lasts four milliseconds in 32 kHz signed PCM.
const (
	SampleRate       = 32000
	SamplesPerSymbol = SampleRate / 250
)

// Sound is a Fari symbol in its acoustic spelling. Zero has a pitch of its
// own. Silence means an absent channel.
type Sound [SamplesPerSymbol]int16

// The slow score and the acoustic alphabet share one scale. 01..15 are D
// Dorian from D3 to D5. 00 is the C just below it. Fast cells sound two
// octaves higher so even the lowest note completes two cycles in one cell.
// 16..63 continue in quarter-tone steps up to D7. Rounded millihertz values
// fix the waveform independently of platform floating-point libraries.
var milliHz = [...]uint32{
	130813, 146832, 164814, 174614, 195998, 220000, 246942, 261626,
	293665, 329628, 349228, 391995, 440000, 493883, 523251, 587330,
	604540, 622254, 640487, 659255, 678573, 698456, 718923, 739989,
	761672, 783991, 806964, 830609, 854948, 880000, 905786, 932328,
	959647, 987767, 1016710, 1046502, 1077167, 1108731, 1141219, 1174659,
	1209079, 1244508, 1280975, 1318510, 1357146, 1396913, 1437846, 1479978,
	1523344, 1567982, 1613927, 1661219, 1709896, 1760000, 1811572, 1864655,
	1919294, 1975533, 2033421, 2093005, 2154334, 2217461, 2282438, 2349318,
}

// Frequency returns the symbol's concert pitch in Hz.
func Frequency(symbol uint16) (float64, error) {
	if int(symbol) >= len(milliHz) {
		return 0, fmt.Errorf("symbol %d outside 00–63", symbol)
	}
	return float64(milliHz[symbol]) / 1000, nil
}

// A fixed-point oscillator keeps spelling byte-exact across architectures.
// Each half cycle follows a signed parabola. The parabolic envelope
// starts and ends at zero so any pair of consecutive cells can be joined.
func soundTable() [MaxSymbol64 + 1]Sound {
	var sounds [MaxSymbol64 + 1]Sound
	const half = int64(SampleRate * 1000 / 2)
	const last = SamplesPerSymbol - 1
	for symbol, hz := range milliHz {
		for i := int64(0); i <= last; i++ {
			phase := (i * int64(hz) * 4) % (2 * half)
			x := phase % half
			sample := 4 * x * (half - x) / (half * half / 8192)
			if phase >= half {
				sample = -sample
			}
			sounds[symbol][i] = int16(sample * 4 * i * (last - i) / (last * last))
		}
	}
	return sounds
}

var (
	sounds              = soundTable()
	soundIndex          = buildSoundIndex(sounds)
	errUnrecognizedSound = errors.New("unrecognized Fari sound")
)

func soundSlotHash(s *Sound) uint8 {
	h := uint32(uint16(s[17]))*0x9e3779b1 ^ uint32(uint16(s[53]))*0x85ebca6b ^ uint32(uint16(s[91]))*0xc2b2ae35
	return uint8(h >> 24)
}

func buildSoundIndex(table [MaxSymbol64 + 1]Sound) [256]uint8 {
	var idx [256]uint8
	for i := range table {
		h := soundSlotHash(&table[i])
		for idx[h] != 0 {
			h++
		}
		idx[h] = uint8(i + 1)
	}
	return idx
}

// SoundOf and Sound.Symbol are exact inverses for all 64 Fari symbols.
func SoundOf(symbol uint16) (Sound, error) {
	if int(symbol) >= len(sounds) {
		return Sound{}, fmt.Errorf("symbol %d outside 00–63", symbol)
	}
	return sounds[symbol], nil
}

// Symbol decodes a canonical cell. Resampling or editing the cell invalidates it.
func (s Sound) Symbol() (uint16, error) {
	h := soundSlotHash(&s)
	for {
		slot := soundIndex[h]
		if slot == 0 {
			return 0, errUnrecognizedSound
		}
		sym := uint16(slot - 1)
		if s == sounds[sym] {
			return sym, nil
		}
		h++
	}
}
